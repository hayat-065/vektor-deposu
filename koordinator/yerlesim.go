package koordinator

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"vektordeposu/kumepb"
	"vektordeposu/vektor"
)

type Yerlesim interface {
	Ekle(ctx context.Context, id uint64, metin string, v []byte) error
	Getir(ctx context.Context, id uint64) (string, error)
	Sor(ctx context.Context, v []byte, k int) (sonuclar []vektor.Sonuc, cevapVeren, sorgulanan int, err error)
	Toplam() int
}

var (
	ErrVar           = errors.New("VAR")
	ErrYetersizKopya = errors.New("YETERSIZ_KOPYA")
	ErrBulunamadi    = errors.New("NOT_FOUND")
	ErrErisilemez    = errors.New("ERISILEMEZ")
	ErrYapilmadi     = errors.New("henüz yazılmadı")
)

const toplamShard = 64

type ShardYerlesim struct {
	kume  *Kume
	kopya int    // R (kopya sayısı)
	veri  string // katalog.log'un bulunduğu klasör

	mu           sync.RWMutex
	katalog      map[uint64][]uint32 // id -> kaydın tutulduğu düğüm ID'leri
	islemdekiler map[uint64]bool     // aynı anda aynı id için gelen eşzamanlı ADD koruması
	katalogDosya *os.File
}

// YeniShardYerlesim, katalog.log dosyasını açar, varsa önceki kayıtları kurtarır ve yerleşimi başlatır.
func YeniShardYerlesim(kume *Kume, kopya int, veri string) (*ShardYerlesim, error) {
	if err := os.MkdirAll(veri, 0o755); err != nil {
		return nil, err
	}

	katalogYol := filepath.Join(veri, "katalog.log")
	dosya, err := os.OpenFile(katalogYol, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}

	y := &ShardYerlesim{
		kume:         kume,
		kopya:        kopya,
		veri:         veri,
		katalog:      make(map[uint64][]uint32),
		islemdekiler: make(map[uint64]bool),
		katalogDosya: dosya,
	}

	if err := y.kataloguYukle(); err != nil {
		dosya.Close()
		return nil, err
	}

	return y, nil
}

// kataloguYukle, koordinatör yeniden başladığında katalog.log dosyasını okuyarak
// geçerli satırları belleğe yükler ve yarım kalmış son satırı ftruncate ile keser.
func (y *ShardYerlesim) kataloguYukle() error {
	scanner := bufio.NewScanner(y.katalogDosya)
	var gecerliBayt int64 = 0

	for scanner.Scan() {
		hamSatir := scanner.Text()
		satirBoyutu := int64(len(hamSatir)) + 1 // '\n' dahil

		parcalar := strings.Fields(hamSatir)
		if len(parcalar) < 2 {
			break // bozuk veya yarım satır
		}

		id, err := strconv.ParseUint(parcalar[0], 10, 64)
		if err != nil {
			break
		}

		dugumParcalari := strings.Split(parcalar[1], ",")
		var dugumler []uint32
		gecerli := true
		for _, dp := range dugumParcalari {
			did, err := strconv.ParseUint(dp, 10, 32)
			if err != nil {
				gecerli = false
				break
			}
			dugumler = append(dugumler, uint32(did))
		}
		if !gecerli || len(dugumler) == 0 {
			break
		}

		y.katalog[id] = dugumler
		gecerliBayt += satirBoyutu
	}

	// Sondaki yarım kalmış satır varsa kes ve imleci dosya sonuna al
	if err := y.katalogDosya.Truncate(gecerliBayt); err != nil {
		return err
	}
	_, err := y.katalogDosya.Seek(gecerliBayt, 0)
	return err
}

// shardAdaylari, verilen id için shard haritasına göre öncelikli R düğümü ve
// arkasından olası hata durumlarında denenecek yedek canlı düğümleri sırayla döndürür.
func (y *ShardYerlesim) shardAdaylari(id uint64) []Uye {
	canlilar := y.kume.CanliUyeler()
	n := len(canlilar)
	if n == 0 {
		return nil
	}

	shardID := int(id % toplamShard)
	baslangic := shardID % n

	adaylar := make([]Uye, 0, n)
	for i := 0; i < n; i++ {
		adaylar = append(adaylar, canlilar[(baslangic+i)%n])
	}
	return adaylar
}

// Ekle, kaydı paralel olarak R farklı canlı düğüme yazar, başarısız olanların yerine
// yedek düğüm dener ve R onay toplandığında katalog.log'a fsync ile kaydeder.
func (y *ShardYerlesim) Ekle(ctx context.Context, id uint64, metin string, v []byte) error {
	y.mu.Lock()
	if _, varMi := y.katalog[id]; varMi {
		y.mu.Unlock()
		return ErrVar
	}
	if y.islemdekiler[id] {
		y.mu.Unlock()
		return ErrVar
	}
	y.islemdekiler[id] = true
	y.mu.Unlock()

	// İşlem bitiminde veya hata durumunda kilidi temizle
	defer func() {
		y.mu.Lock()
		delete(y.islemdekiler, id)
		y.mu.Unlock()
	}()

	adaylar := y.shardAdaylari(id)
	if len(adaylar) < y.kopya {
		return ErrYetersizKopya
	}

	var basariliDugumler []uint32
	denenenIndex := 0

	// R kopya tamamlanana kadar paralel gruplar halinde düğümlere yaz
	for len(basariliDugumler) < y.kopya && denenenIndex < len(adaylar) {
		gereken := y.kopya - len(basariliDugumler)
		bitis := denenenIndex + gereken
		if bitis > len(adaylar) {
			bitis = len(adaylar)
		}

		grup := adaylar[denenenIndex:bitis]
		denenenIndex = bitis

		var wg sync.WaitGroup
		var grupMu sync.Mutex

		for _, uye := range grup {
			wg.Add(1)
			go func(u Uye) {
				defer wg.Done()
				c, err := y.kume.Istemci(u.ID)
				if err != nil {
					return
				}
				rpcCtx, iptal := context.WithTimeout(ctx, 3*time.Second)
				defer iptal()

				_, err = c.Kaydet(rpcCtx, &kumepb.KaydetIstek{
					Id:     id,
					Metin:  metin,
					Vektor: v,
				})
				if err == nil {
					grupMu.Lock()
					basariliDugumler = append(basariliDugumler, u.ID)
					grupMu.Unlock()
				}
			}(uye)
		}
		wg.Wait()
	}

	if len(basariliDugumler) < y.kopya {
		return ErrYetersizKopya
	}

	// R onay tamamlandı -> katalog.log'a yaz -> fsync -> belleğe ekle
	y.mu.Lock()
	defer y.mu.Unlock()

	if _, varMi := y.katalog[id]; varMi {
		return ErrVar
	}

	idStrList := make([]string, len(basariliDugumler))
	for i, did := range basariliDugumler {
		idStrList[i] = strconv.FormatUint(uint64(did), 10)
	}
	satir := fmt.Sprintf("%d %s\n", id, strings.Join(idStrList, ","))

	if _, err := y.katalogDosya.WriteString(satir); err != nil {
		return err
	}
	if err := y.katalogDosya.Sync(); err != nil {
		return err
	}

	y.katalog[id] = basariliDugumler
	return nil
}

// Getir, kaydın kopyalarını (önce canlı olanları, her biri 1 sn zaman aşımıyla) sırayla dener.
func (y *ShardYerlesim) Getir(ctx context.Context, id uint64) (string, error) {
	y.mu.RLock()
	kopyalar, ok := y.katalog[id]
	if !ok {
		y.mu.RUnlock()
		return "", ErrBulunamadi
	}
	// Dilimi kopyala ki kilit dışında güvenle okuyabilelim
	dugumIDleri := append([]uint32(nil), kopyalar...)
	y.mu.RUnlock()

	var canliOncelikli []uint32
	var oluYedek []uint32
	for _, did := range dugumIDleri {
		if u, varMi := y.kume.Uye(did); varMi && u.Canli {
			canliOncelikli = append(canliOncelikli, did)
		} else {
			oluYedek = append(oluYedek, did)
		}
	}
	siraliDugumler := append(canliOncelikli, oluYedek...)

	for _, did := range siraliDugumler {
		c, err := y.kume.Istemci(did)
		if err != nil {
			continue
		}
		rpcCtx, iptal := context.WithTimeout(ctx, time.Second)
		cevap, err := c.Getir(rpcCtx, &kumepb.GetirIstek{Id: id})
		iptal()

		if err == nil && cevap.Bulundu {
			return cevap.Metin, nil
		}
	}

	return "", ErrErisilemez
}

// Sor, bütün canlı düğümlere paralel Ara isteği atar (scatter), sonuçları tekilleştirip
// katalog doğrulaması yaparak en iyi k tanesini döndürür (gather).
func (y *ShardYerlesim) Sor(ctx context.Context, v []byte, k int) ([]vektor.Sonuc, int, int, error) {
	canlilar := y.kume.CanliUyeler()
	sorgulanan := len(canlilar)
	if sorgulanan == 0 {
		return nil, 0, 0, nil
	}

	var wg sync.WaitGroup
	var sonucMu sync.Mutex
	cevapVeren := 0
	gorulenID := make(map[uint64]bool)
	var birlesik []vektor.Sonuc

	for _, uye := range canlilar {
		wg.Add(1)
		go func(u Uye) {
			defer wg.Done()
			c, err := y.kume.Istemci(u.ID)
			if err != nil {
				return
			}
			rpcCtx, iptal := context.WithTimeout(ctx, 2*time.Second)
			cevap, err := c.Ara(rpcCtx, &kumepb.AraIstek{
				Vektor: v,
				K:      uint32(k),
			})
			iptal()
			if err != nil {
				return
			}

			sonucMu.Lock()
			cevapVeren++
			for _, s := range cevap.Sonuclar {
				if gorulenID[s.Id] {
					continue
				}
				y.mu.RLock()
				_, katalogda := y.katalog[s.Id]
				y.mu.RUnlock()

				if katalogda {
					gorulenID[s.Id] = true
					birlesik = append(birlesik, vektor.Sonuc{
						ID:    s.Id,
						Skor:  s.Skor,
						Metin: s.Metin,
					})
				}
			}
			sonucMu.Unlock()
		}(uye)
	}
	wg.Wait()

	return vektor.EnIyiK(birlesik, k), cevapVeren, sorgulanan, nil
}

func (y *ShardYerlesim) Toplam() int {
	y.mu.RLock()
	defer y.mu.RUnlock()
	return len(y.katalog)
}