package dugum

// ★★★ BU DOSYA SİZİN YAZACAĞINIZ KISIMDIR (Görev A: sistem çağrılarıyla diske yazma) ★★★
//
// DiskDepo, Depo arayüzünü (depo.go) diske yazarak gerçekleştirmektedir. Düğüm
// "-depo disk" parametresiyle (docker-compose.yml'de DEPO=disk) bu depoyu kullanmaktadır.
// Bütün ayrıntılar ödev dokümanının "Görev A" bölümündedir. Özet:
//
// DOSYALAR (veri klasöründe, ikisi de yalnızca sona ekleme ile yazılmaktadır):
//
//	metin.dat   [id: uint64][uzunluk: uint32][crc32: uint32][metin: uzunluk bayt]
//	vektor.dat  [id: uint64][384 × float32]            (sabit 1544 bayt)
//
//	Bütün sayılar little-endian'dır. crc32, metin baytlarının IEEE CRC32 değeridir.
//
// KAYDET (yazma sırası değiştirilmemelidir):
//
//  1. metin.dat sonuna ekleyiniz → fsync
//  2. vektor.dat sonuna ekleyiniz → fsync
//  3. Ancak bundan sonra nil döndürünüz.
//
//	Aynı id ikinci kez gelirse diske yazmadan nil döndürünüz.
//
// AÇILIŞ (kill -9 sonrası kurtarma):
//
//  1. metin.dat'ı baştan okuyunuz, her kaydın CRC'sini doğrulayınız ve bellekte
//     id → dosya ofseti haritasını kurunuz. Sondaki yarım ya da bozuk kaydı
//     ftruncate ile kesiniz.
//  2. vektor.dat boyutu 1544'ün katı değilse sondaki yarım kaydı kesiniz.
//     (metin.dat'ta olmayan id'lerin vektörleri ne olacak? Kurgulayınız.)
//  3. vektor.dat'ı mmap ile belleğe eşleyiniz.
//
// ARA:
//
//	mmap edilmiş vektor.dat üzerinde brute-force iç çarpım yapınız (vektor.IcCarpim,
//	vektor.EnIyiK hazırdır). Dosya büyüdükçe eşlemenin nasıl genişletileceğini
//	kurgulayınız ve README'de açıklayınız. Ara sürerken Kaydet gelebilmektedir.
//
// Kullanılabilecek paketler: os, syscall, golang.org/x/sys/unix, encoding/binary,
// hash/crc32, sync. Hazır veritabanı kütüphanesi kullanılamaz.
//
// ─────────────────────────────────────────────────────────────────────────────
// İŞ BÖLÜMÜ (bu dosyada iki kişi çalışmaktadır):
//
//	Baha : dosya biçimleri, AcDiskDepo (açma + kurtarma), Kaydet (write + fsync),
//	       Getir (pread), Sayi, Kapat; CRC32 doğrulama; iki dosyanın hizalanması.
//	Efe  : vektor.dat'ın mmap ile eşlenmesi (mmapGuncelleLocked, mmapKapatLocked)
//	       ve Ara. Efe'nin alanları (vektorMmap, vektorBoyut) ve kancaları hazır
//	       bırakılmıştır; dosyanın sonundaki "EFE" bölümüne bakınız.
//
// KİLİT TASARIMI (iki kilit, sıra her zaman yazmaMu → mu):
//
//	yazmaMu (sync.Mutex)   : Kaydet çağrılarını sıraya koyar. Yavaş olan write ve
//	                         fsync bu kilit altında yapılır.
//	mu      (sync.RWMutex) : bellek indeksini, kayıt sayaçlarını ve mmap alanlarını
//	                         korur. Kaydet bu kilidi yalnızca fsync'ler BİTTİKTEN
//	                         sonra, indeksi güncellerken çok kısa süre alır.
//
//	Böylece bir Kaydet fsync'te beklerken Getir, Sayi ve Ara (mu.RLock) bloklanmaz.
// ─────────────────────────────────────────────────────────────────────────────

import (
	"bufio"           // NewReaderSize: açılışta dosyaları az sistem çağrısıyla taramak için
	"encoding/binary" // LittleEndian: kayıt başlıklarının bayt düzeni
	"errors"          // New, Is
	"fmt"             // Errorf
	"hash/crc32"      // ChecksumIEEE: metin baytlarının bütünlük denetimi
	"io"              // ReadFull, NewSectionReader, EOF, ErrUnexpectedEOF
	"os"              // OpenFile, File (Write → write, Sync → fsync, ReadAt → pread64, Truncate → ftruncate)
	"path/filepath"   // Join
	"runtime"         // GOOS: Windows'ta dizin fsync / O_APPEND truncate farkı için
	"sync"            // Mutex, RWMutex
	"unsafe"          // Slice, Pointer: mmap edilmiş baytları kopyalamadan []float32 olarak okumak için

	"golang.org/x/sys/unix" // Mmap, Munmap

	"vektordeposu/vektor" // Bayt (1536), Sonuc, IcCarpim, EnIyiK
)

// ─────────────────────────────────────────────────────────────── BAHA: sabitler

const (
	metinDosyaAdi  = "metin.dat"
	vektorDosyaAdi = "vektor.dat"

	// metinBaslikBoyut: metin.dat kaydının sabit başlığı = id(8) + uzunluk(4) + crc32(4).
	metinBaslikBoyut = 8 + 4 + 4 // 16

	// vektorBaytBoyut: bir vektörün bayt uzunluğu = 384 × float32 = 1536.
	vektorBaytBoyut = vektor.Bayt

	// vektorKayitBoyut: vektor.dat kaydı = id(8) + vektör(1536) = 1544 bayt (sabit).
	vektorKayitBoyut = 8 + vektorBaytBoyut // 1544

	// maksMetinBayt: istemci protokolündeki üst sınırla aynıdır (koordinator.MaksMetin).
	// Açılışta bundan büyük bir "uzunluk" alanı görülürse başlık bozuk sayılmaktadır.
	maksMetinBayt = 4096
)

var (
	errDepoKapali = errors.New("disk deposu kapatıldı")
	errBosMetin   = errors.New("metin boş olamaz")
)

// metinKonum, bellek indeksinin değeridir: kaydın metin.dat'taki yeri.
type metinKonum struct {
	ofset   int64  // kaydın BAŞLIĞININ metin.dat içindeki ofseti; metin ofset+16'dan başlar
	uzunluk uint32 // metnin bayt uzunluğu
}

// ─────────────────────────────────────────────────────────────── ORTAK: yapı

type DiskDepo struct {
	klasor string

	// Kilitler (bkz. dosya başındaki "KİLİT TASARIMI"). Sıra: yazmaMu → mu.
	yazmaMu sync.Mutex   // Kaydet'leri sıraya koyar; write + fsync bunun altında yapılır
	mu      sync.RWMutex // indeks, vektorBoyut ve vektorMmap'i korur

	// Açık dosyalar. İkisi de O_RDWR|O_CREAT|O_APPEND ile açılır (O_TRUNC ASLA).
	metinDosya  *os.File
	vektorDosya *os.File

	// Bellek indeksi: id → {ofset, uzunluk}. Açılışta metin.dat taranarak kurulur.
	indeks map[uint64]metinKonum // mu ile korunur

	// metinBoyut: metin.dat'ın geçerli sonu = bir sonraki kaydın yazılacağı ofset.
	// Yalnızca yazmaMu tutulurken (Kaydet, AcDiskDepo) okunur ve değiştirilir.
	metinBoyut int64

	// ── Efe'nin (mmap + Ara) kullanacağı alanlar ──
	vektorBoyut int64  // vektor.dat'taki TAMAMLANMIŞ kayıtların bayt boyu (kayıt sayısı × 1544); mu ile korunur
	vektorMmap  []byte // vektor.dat'ın mmap edilmiş bölgesi (Efe doldurur); mu ile korunur

	// fsyncEt: her Kaydet'te fsync yapılıp yapılmayacağı. AcDiskDepo HER ZAMAN true
	// ile açar. Yalnızca M2 ölçüm testi (disk_test.go) karşılaştırma için false yapar.
	fsyncEt bool

	// yazmaHatasi: bir write/fsync hatası olduysa buraya yazılır ve sonraki bütün
	// Kaydet çağrıları bu hatayı döndürür. fsync hata verdiğinde çekirdek kirli
	// sayfaları "temiz" işaretlemiş olabileceği için tekrar denemek yanlış bir başarı
	// verebilir; güvenli davranış onay vermemektir. Düğüm yeniden başlatıldığında
	// açılış kurtarması dosyaları tutarlı hâle getirir. yazmaMu ile korunur.
	yazmaHatasi error

	kapali bool // mu ile korunur (Kapat ikisini de tutarak değiştirir)
}

// ─────────────────────────────────────────────────────────────── BAHA: açılış

// AcDiskDepo, klasördeki dosyaları açmakta (yoksa oluşturmakta), kurtarma
// adımlarını uygulamakta ve depoyu kullanıma hazırlamaktadır.
//
// Sistem çağrıları: mkdirat, openat(O_RDWR|O_CREAT|O_APPEND), fsync(klasör),
// fstat, pread64/read (tarama), ftruncate + fsync (gerekirse).
func AcDiskDepo(klasor string) (*DiskDepo, error) {
	if err := os.MkdirAll(klasor, 0o755); err != nil {
		return nil, err
	}

	metinDosya, metinYeni, err := dosyaAc(filepath.Join(klasor, metinDosyaAdi))
	if err != nil {
		return nil, err
	}
	vektorDosya, vektorYeni, err := dosyaAc(filepath.Join(klasor, vektorDosyaAdi))
	if err != nil {
		metinDosya.Close()
		return nil, err
	}

	// Yeni oluşturulan bir dosyanın kendisini fsync etmek, dosyanın KLASÖRDEKİ
	// ADININ (dizin kaydının) kalıcı olduğunu garanti etmez. Dosyalardan biri ilk
	// kez oluşturulduysa klasörün kendisi de fsync edilir.
	if metinYeni || vektorYeni {
		if err := klasoruSenkronla(klasor); err != nil {
			metinDosya.Close()
			vektorDosya.Close()
			return nil, fmt.Errorf("veri klasörü fsync edilemedi: %w", err)
		}
	}

	d := &DiskDepo{
		klasor:      klasor,
		metinDosya:  metinDosya,
		vektorDosya: vektorDosya,
		indeks:      make(map[uint64]metinKonum),
		fsyncEt:     true, // teslim edilen kodda fsync her zaman açıktır
	}

	if err := d.kurtar(); err != nil {
		d.dosyalariKapat()
		return nil, fmt.Errorf("kurtarma başarısız: %w", err)
	}

	// 5.3 adım 3: vektor.dat mmap ile belleğe eşlenir (Efe'nin kancası).
	d.mu.Lock()
	err = d.mmapGuncelleLocked()
	d.mu.Unlock()
	if err != nil {
		d.dosyalariKapat()
		return nil, fmt.Errorf("vektor.dat mmap edilemedi: %w", err)
	}

	logf("disk deposu açıldı: %s (%d kayıt, metin.dat %d bayt, vektor.dat %d bayt)",
		klasor, len(d.indeks), d.metinBoyut, d.vektorBoyut)
	return d, nil
}

// dosyaAc, dosyayı O_RDWR|O_CREAT|O_APPEND ile açmaktadır.
//
//   - O_APPEND: her write, çekirdek tarafından atomik olarak dosyanın o anki
//     sonuna yapılır (append-only). Ofseti kendimiz tutmamız gerekmez.
//   - O_CREAT: dosya yoksa oluşturulur.
//   - O_TRUNC BİLEREK KULLANILMAZ: açılışta dosyayı sıfırlar ve kurtarılacak
//     bütün kayıtları siler.
//
// yeni=true, dosyanın bu çağrıda oluşturulduğunu göstermektedir (klasör fsync'i için).
func dosyaAc(yol string) (f *os.File, yeni bool, err error) {
	if _, err := os.Stat(yol); errors.Is(err, os.ErrNotExist) {
		yeni = true
	} else if err != nil {
		return nil, false, err
	}
	f, err = os.OpenFile(yol, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644) // → openat
	if err != nil {
		return nil, false, err
	}
	return f, yeni, nil
}

// klasoruSenkronla, klasörü açıp fsync etmektedir: d, _ := os.Open(klasor); d.Sync().
// Linux/macOS/Docker ortamında dosya adının dizin kaydını kalıcı kılar. Windows'ta
// dizin tanıtıcısı üzerinde FlushFileBuffers (Sync) desteklenmediği için atlanır.
func klasoruSenkronla(klasor string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	k, err := os.Open(klasor) // → openat(O_RDONLY|O_DIRECTORY)
	if err != nil {
		return err
	}
	if err := k.Sync(); err != nil { // → fsync(klasör fd)
		k.Close()
		return err
	}
	return k.Close()
}

// metinKaydi, açılış taramasında bulunan geçerli bir metin.dat kaydıdır.
type metinKaydi struct {
	id    uint64
	konum metinKonum
}

// kurtar, kill -9 (ya da elektrik kesintisi) sonrasında iki dosyayı tutarlı hâle
// getirmekte ve bellek indeksini kurmaktadır. Yalnızca AcDiskDepo'dan çağrılır.
//
//  1. metin.dat baştan taranır; yarım/bozuk ilk kayıtta durulur, sonrası kesilir.
//  2. vektor.dat boyutu 1544'ün katı değilse sondaki yarım kayıt kesilir.
//  3. İki dosya baştan karşılaştırılır; ortak geçerli önekten (aynı sıradaki aynı
//     id'ler) sonrası her iki dosyadan da kesilir.
func (d *DiskDepo) kurtar() error {
	// ── 1. metin.dat: tara, CRC doğrula, gerekirse kes ──
	kayitlar, gecerliSon, metinBoy, err := metinTara(d.metinDosya)
	if err != nil {
		return fmt.Errorf("metin.dat okunamadı: %w", err)
	}
	if gecerliSon < metinBoy {
		logf("kurtarma: metin.dat sonundaki %d bayt yarım/bozuk kayıt kesiliyor (ofset %d)",
			metinBoy-gecerliSon, gecerliSon)
		if err := kesVeSenkronla(d.metinDosya, gecerliSon); err != nil {
			return fmt.Errorf("metin.dat kesilemedi: %w", err)
		}
	}

	// ── 2. vektor.dat: boyut 1544'ün katı mı? ──
	st, err := d.vektorDosya.Stat() // → fstat
	if err != nil {
		return err
	}
	vektorBoy := st.Size()
	if fazla := vektorBoy % vektorKayitBoyut; fazla != 0 {
		logf("kurtarma: vektor.dat sonundaki %d baytlık yarım kayıt kesiliyor", fazla)
		vektorBoy -= fazla
		if err := kesVeSenkronla(d.vektorDosya, vektorBoy); err != nil {
			return fmt.Errorf("vektor.dat kesilemedi: %w", err)
		}
	}
	vektorSayi := int(vektorBoy / vektorKayitBoyut)

	// ── 3. İki dosyayı hizala: ortak geçerli önek ──
	//
	// Kaydet her zaman önce metin.dat'a, sonra vektor.dat'a yazdığı için sağlam
	// bir depoda i. metin kaydı ile i. vektör kaydının id'si aynıdır. Baştan
	// karşılaştırıp id'lerin ilk ayrıldığı yere kadar olan kısmı (ortakSayi)
	// buluyoruz.
	ortakSayi, err := ortakOnek(d.vektorDosya, kayitlar, vektorSayi)
	if err != nil {
		return fmt.Errorf("vektor.dat okunamadı: %w", err)
	}

	// Durum A: metin.dat fazla. Tipik sebep: metin.dat yazılıp fsync edildi, vektor.dat
	// bitmeden kill -9 geldi. Bu kayıt koordinatöre hiç onaylanmadı (onay iki fsync'ten
	// sonra verilir). Kesilir ve indekse alınmaz; böylece koordinatör aynı id'yi tekrar
	// gönderdiğinde "zaten var" denip vektörü eksik bir kayıt oluşmaz.
	if ortakSayi < len(kayitlar) {
		yeniSon := kayitlar[ortakSayi].konum.ofset
		logf("kurtarma: metin.dat'ta vektörü olmayan %d kayıt kesiliyor (ofset %d)",
			len(kayitlar)-ortakSayi, yeniSon)
		if err := kesVeSenkronla(d.metinDosya, yeniSon); err != nil {
			return fmt.Errorf("metin.dat hizalanamadı: %w", err)
		}
		kayitlar = kayitlar[:ortakSayi]
		gecerliSon = yeniSon
	}

	// Durum B: vektor.dat fazla (metin.dat'ta karşılığı olmayan "yetim" vektör; ör.
	// metin.dat'taki bozuk kayıt 1. adımda kesildiyse). ortakSayi × 1544'e kesilir.
	if ortakSayi < vektorSayi {
		yeniBoy := int64(ortakSayi) * vektorKayitBoyut
		logf("kurtarma: vektor.dat'ta metni olmayan %d kayıt kesiliyor", vektorSayi-ortakSayi)
		if err := kesVeSenkronla(d.vektorDosya, yeniBoy); err != nil {
			return fmt.Errorf("vektor.dat hizalanamadı: %w", err)
		}
		vektorBoy = yeniBoy
	}

	// ── Bellek indeksini kur ──
	for _, k := range kayitlar {
		d.indeks[k.id] = k.konum
	}
	d.metinBoyut = gecerliSon
	d.vektorBoyut = vektorBoy
	return nil
}

// metinTara, metin.dat'ı baştan sona okumaktadır. Her kaydın başlığını okur,
// uzunluğu ve CRC32'yi doğrular. İlk yarım ya da bozuk kayıtta durur.
//
// Dönüş: geçerli kayıtlar (dosyadaki sırasıyla), son geçerli kaydın bittiği ofset,
// dosyanın gerçek boyu. Gerçek bir G/Ç hatasında (EIO gibi) err döner; bu durumda
// HİÇBİR ŞEY KESİLMEZ (sağlam veriyi okuma hatası yüzünden silmemek için).
//
// Dosya, bufio ile büyük parçalar hâlinde okunur (io.SectionReader → pread64);
// böylece kayıt başına iki sistem çağrısı yerine MB başına bir çağrı yapılır.
func metinTara(f *os.File) (kayitlar []metinKaydi, gecerliSon, boy int64, err error) {
	st, err := f.Stat() // → fstat
	if err != nil {
		return nil, 0, 0, err
	}
	boy = st.Size()
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, boy), 1<<20)

	baslik := make([]byte, metinBaslikBoyut)
	metin := make([]byte, maksMetinBayt)
	var ofset int64
	for ofset < boy {
		// Başlık: 16 bayt tam okunamıyorsa kayıt yarımdır.
		if _, err := io.ReadFull(r, baslik); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return nil, 0, 0, err
		}
		id := binary.LittleEndian.Uint64(baslik[0:8])
		uzunluk := binary.LittleEndian.Uint32(baslik[8:12])
		crc := binary.LittleEndian.Uint32(baslik[12:16])

		// Saçma uzunluk → başlık bozuk. (uzunluk=0 da reddedilir: sıfırlarla dolu bir
		// alan id=0, uzunluk=0, crc=0 olarak okunur ve boş metnin CRC'si de 0'dır;
		// reddetmeseydik çöp veri geçerli kayıt sanılabilirdi.)
		if uzunluk == 0 || uzunluk > maksMetinBayt {
			break
		}
		// Metin: uzunluk bayt tam okunamıyorsa kayıt yarımdır (yazma ortasında kill -9).
		m := metin[:uzunluk]
		if _, err := io.ReadFull(r, m); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return nil, 0, 0, err
		}
		// CRC32 uyuşmuyorsa içerik bozuktur.
		if crc32.ChecksumIEEE(m) != crc {
			break
		}
		kayitlar = append(kayitlar, metinKaydi{id: id, konum: metinKonum{ofset: ofset, uzunluk: uzunluk}})
		ofset += metinBaslikBoyut + int64(uzunluk)
	}
	return kayitlar, ofset, boy, nil
}

// ortakOnek, vektor.dat'taki kayıtların id'lerini metin.dat'tan gelen kayıtlarla
// sırayla karşılaştırmakta ve baştan itibaren kaç kaydın eşleştiğini döndürmektedir.
func ortakOnek(f *os.File, kayitlar []metinKaydi, vektorSayi int) (int, error) {
	n := min(len(kayitlar), vektorSayi)
	if n == 0 {
		return 0, nil
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, 0, int64(n)*vektorKayitBoyut), 1<<20)
	idBayt := make([]byte, 8)
	for i := 0; i < n; i++ {
		if _, err := io.ReadFull(r, idBayt); err != nil {
			return 0, err
		}
		if binary.LittleEndian.Uint64(idBayt) != kayitlar[i].id {
			return i, nil
		}
		if _, err := r.Discard(vektorBaytBoyut); err != nil { // vektörün kendisi gerekmiyor
			return 0, err
		}
	}
	return n, nil
}

// kesVeSenkronla, dosyayı verilen boya keser (ftruncate) ve fsync eder. fsync
// yapılmazsa kesme işleminin kendisi de bir elektrik kesintisinde kaybolabilir.
// (Not: bu fsync fsyncEt'ten bağımsızdır; kurtarma her zaman kalıcı yapılır.)
func kesVeSenkronla(f *os.File, boy int64) error {
	if runtime.GOOS == "windows" {
		// Windows'ta Go'nun O_APPEND bayrağı FILE_WRITE_DATA erişimini kaldırdığı
		// için açık tanıtıcıda SetEndOfFile (Truncate) erişim hatası verir.
		// Yalnızca Windows'ta geliştirme testleri için geçici O_RDWR tanıtıcı kullanılır.
		w, err := os.OpenFile(f.Name(), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		if err := w.Truncate(boy); err != nil {
			w.Close()
			return err
		}
		if err := w.Sync(); err != nil {
			w.Close()
			return err
		}
		return w.Close()
	}
	if err := f.Truncate(boy); err != nil { // → ftruncate
		return err
	}
	return f.Sync() // → fsync
}

// ─────────────────────────────────────────────────────────────── BAHA: Kaydet

// Kaydet, kaydı kalıcı olarak saklamaktadır. nil döndüyse kayıt iki dosyada da
// fsync ile diske yazılmıştır; süreç hemen ardından kill -9 ile öldürülse bile
// kaybolmaz. Aynı id ikinci kez gelirse hiçbir şey yazılmadan nil döner.
//
// Sistem çağrıları (strace -f -y -e trace=write,fsync):
//
//	write(metin.dat, 16+n bayt)  →  fsync(metin.dat)
//	write(vektor.dat, 1544 bayt) →  fsync(vektor.dat)
func (d *DiskDepo) Kaydet(id uint64, metin string, v []byte) error {
	// 0. Girdi denetimi (diske hiçbir şey yazılmadan).
	if len(v) != vektorBaytBoyut {
		return fmt.Errorf("vektör %d bayt olmalıdır, %d bayt geldi", vektorBaytBoyut, len(v))
	}
	if len(metin) == 0 {
		return errBosMetin
	}
	if len(metin) > maksMetinBayt {
		return fmt.Errorf("metin en fazla %d bayt olabilir, %d bayt geldi", maksMetinBayt, len(metin))
	}

	// Eşzamanlı Kaydet'ler burada sıraya girer. Disk G/Ç'si bu kilit altındadır.
	d.yazmaMu.Lock()
	defer d.yazmaMu.Unlock()

	// 1. Idempotent denetim: id zaten varsa diske yazmadan başarılı dön.
	d.mu.RLock()
	kapali := d.kapali
	_, varMi := d.indeks[id]
	d.mu.RUnlock()
	if kapali {
		return errDepoKapali
	}
	if varMi {
		return nil
	}
	if d.yazmaHatasi != nil {
		return fmt.Errorf("depo önceki bir yazma hatası nedeniyle yazmaya kapalı: %w", d.yazmaHatasi)
	}

	// 2. metin.dat kaydı: [id:8][uzunluk:4][crc32:4][metin:n] tek tamponda hazırlanır
	//    ve TEK write ile sona eklenir.
	metinBayt := []byte(metin)
	kayit := make([]byte, metinBaslikBoyut+len(metinBayt))
	binary.LittleEndian.PutUint64(kayit[0:8], id)
	binary.LittleEndian.PutUint32(kayit[8:12], uint32(len(metinBayt)))
	binary.LittleEndian.PutUint32(kayit[12:16], crc32.ChecksumIEEE(metinBayt))
	copy(kayit[metinBaslikBoyut:], metinBayt)

	ofset := d.metinBoyut // O_APPEND ile yazılacağı yer = dosyanın geçerli sonu
	if err := d.sonaEkle(d.metinDosya, kayit); err != nil {
		return err
	}

	// 3. vektor.dat kaydı: [id:8][vektör:1536] = 1544 bayt, TEK write ile sona eklenir.
	vkayit := make([]byte, vektorKayitBoyut)
	binary.LittleEndian.PutUint64(vkayit[0:8], id)
	copy(vkayit[8:], v)
	if err := d.sonaEkle(d.vektorDosya, vkayit); err != nil {
		return err
	}

	// 4. İki fsync de bitti: kayıt artık kalıcı. Şimdi bellek indeksi güncellenir
	//    (mu yalnızca bu kısa bölümde yazma kipinde tutulur).
	d.metinBoyut += int64(len(kayit))
	d.mu.Lock()
	d.indeks[id] = metinKonum{ofset: ofset, uzunluk: uint32(len(metinBayt))}
	d.vektorBoyut += vektorKayitBoyut
	err := d.mmapGuncelleLocked() // Efe: eşleme yeni kaydı kapsayacak şekilde büyütülür
	d.mu.Unlock()
	if err != nil {
		// Kayıt diskte kalıcıdır; yalnızca arama eşlemesi güncellenemedi. Hata dönülür;
		// koordinatör tekrar denerse idempotent kontrol nil döndürecektir.
		return fmt.Errorf("kayıt diske yazıldı ancak mmap güncellenemedi: %w", err)
	}
	return nil
}

// sonaEkle, tamponu dosyanın sonuna yazmakta (write) ve fsyncEt açıksa fsync
// etmektedir. yazmaMu tutulurken çağrılmalıdır. Herhangi bir hata, depoyu
// yazmaya kapatır (bkz. yazmaHatasi).
func (d *DiskDepo) sonaEkle(f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil { // → write (O_APPEND: dosyanın sonuna)
		d.yazmaHatasi = err
		return fmt.Errorf("%s yazılamadı: %w", filepath.Base(f.Name()), err)
	}
	if d.fsyncEt {
		if err := f.Sync(); err != nil { // → fsync: veri ve boyut diske inene kadar bekle
			d.yazmaHatasi = err
			return fmt.Errorf("%s fsync edilemedi: %w", filepath.Base(f.Name()), err)
		}
	}
	return nil
}

// ─────────────────────────────────────────────────────────────── BAHA: Getir

// Getir, id'ye ait metni döndürmektedir. Konum bellek indeksinden alınır, metin
// metin.dat'tan TEK bir pread64 ile (ofset+16'dan uzunluk bayt) okunur. pread
// dosyanın okuma/yazma konumunu değiştirmediği için eşzamanlı Getir'ler ve
// O_APPEND ile yapılan yazmalar birbirini etkilemez.
func (d *DiskDepo) Getir(id uint64) (string, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.kapali {
		return "", false, errDepoKapali
	}
	return d.metinOkuKilitli(id)
}

// metinOkuKilitli, Getir'in gövdesidir; d.mu en az okuma kipinde tutulurken
// çağrılmalıdır (kilidi kendisi almaz). Ara, kendi RLock'u altında bunu
// doğrudan çağırarak metinleri doldurmaktadır (RWMutex iç içe RLock'u
// desteklemediği için Getir'i tekrar çağırmak yerine bu ortak gövde kullanılır).
func (d *DiskDepo) metinOkuKilitli(id uint64) (string, bool, error) {
	k, ok := d.indeks[id]
	if !ok {
		return "", false, nil
	}
	b := make([]byte, k.uzunluk)
	if _, err := d.metinDosya.ReadAt(b, k.ofset+metinBaslikBoyut); err != nil { // → pread64
		return "", false, fmt.Errorf("metin.dat okunamadı (id %d): %w", id, err)
	}
	return string(b), true, nil
}

// ─────────────────────────────────────────────────────────────── BAHA: Sayi, Kapat

// Sayi, depodaki kayıt sayısıdır (kalp atışında koordinatöre bildirilir).
func (d *DiskDepo) Sayi() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.indeks)
}

// Kapat, mmap eşlemesini kaldırmakta (Efe'nin kancası: munmap) ve iki dosyayı
// kapatmaktadır. Devam eden bir Kaydet varsa onun bitmesi beklenir (yazmaMu).
// İkinci kez çağrılırsa hiçbir şey yapmadan nil döner.
func (d *DiskDepo) Kapat() error {
	d.yazmaMu.Lock()
	defer d.yazmaMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.kapali {
		return nil
	}
	d.kapali = true
	err := d.mmapKapatLocked() // → munmap (Efe)
	if e := d.dosyalariKapat(); err == nil {
		err = e
	}
	return err
}

// dosyalariKapat, iki dosyayı kapatmakta ve ilk hatayı döndürmektedir.
func (d *DiskDepo) dosyalariKapat() error {
	var ilk error
	for _, f := range []*os.File{d.metinDosya, d.vektorDosya} {
		if f == nil {
			continue
		}
		if err := f.Close(); err != nil && ilk == nil { // → close
			ilk = err
		}
	}
	return ilk
}

// ═════════════════════════════════════════════════════════════════════════════
// EFE: mmap ile arama. Aşağısı Efe'nin dolduracağı İSKELETTİR. Baha'nın kodu bu
// kancaları doğru yerlerde ve doğru kilitle çağırmaktadır:
//
//	mmapGuncelleLocked: AcDiskDepo sonunda ve her başarılı Kaydet'in sonunda,
//	                    d.mu YAZMA kipinde tutulurken çağrılır. d.vektorBoyut o
//	                    anda vektor.dat'taki tamamlanmış kayıtların bayt boyudur.
//	mmapKapatLocked:    Kapat içinde, d.mu yazma kipinde tutulurken çağrılır.
//	Ara:                d.mu.RLock() altında d.vektorMmap[:d.vektorBoyut] üzerinde
//	                    dolaşmalıdır; metinler için d.indeks + d.metinDosya.ReadAt
//	                    (Getir'deki gibi) kullanılabilir.
// ═════════════════════════════════════════════════════════════════════════════

// efeIlkKapasiteKayit, eşlemenin kurulduğu ilk andaki en az kaç kayıtlık
// olacağıdır. adayKapasite, Ara sırasında biriken aday listesinin üst
// sınırıdır (dolunca vektor.EnIyiK ile budanır, bellek sınırsız büyümez).
const (
	efeIlkKapasiteKayit = 1024
	efeAdayKapasite     = 4096
)

// mmapGuncelleLocked, vektor.dat eşlemesini d.vektorBoyut'u kapsayacak şekilde
// hazırlamaktadır. d.mu YAZMA kipinde tutulurken çağrıldığı için (bkz. dosya
// başındaki KİLİT TASARIMI) eski eşlemeyi hemen kaldırmak güvenlidir: Ara bu
// sırada çalışamaz, Kaydet'in yavaş write+fsync kısmı ise ayrı bir kilit
// (yazmaMu) altında olduğu için zaten bitmiştir.
//
// Eşleme, dosyanın GERÇEK boyutundan daha büyük (iki katına çıkan bir kapasite
// kadar) kurulmaktadır. Linux'ta bir dosyayı kendi boyutundan büyük uzunlukta
// mmap etmek hataya yol açmaz; yalnızca dosyanın GERÇEKTEN kapsadığı kısmın
// ötesine dokunmak SIGBUS ile süreci öldürür. Ara, d.vektorBoyut'u geçmediği
// için bu sınıra hiç dokunmamaktadır. Böylece her Kaydet'te değil, yalnızca
// kapasite dolunca yeniden mmap yapılır.
//
// Boş depoda (d.vektorBoyut == 0) mmap(length=0) EINVAL verdiği için eşleme
// hiç kurulmaz; Ara bu durumda döngüye hiç girmeden boş sonuç döner.
func (d *DiskDepo) mmapGuncelleLocked() error {
	if d.vektorBoyut == 0 {
		return d.mmapKapatLocked() // henüz hiç kayıt yok: eşlemeye gerek yok
	}
	if int64(len(d.vektorMmap)) >= d.vektorBoyut {
		return nil // mevcut eşleme zaten yeterli; yeniden mmap gerekmiyor
	}
	kapasite := int64(efeIlkKapasiteKayit) * vektorKayitBoyut
	for kapasite < d.vektorBoyut {
		kapasite *= 2 // yeterli olana kadar iki katına çıkar
	}
	yeni, err := unix.Mmap(int(d.vektorDosya.Fd()), 0, int(kapasite), unix.PROT_READ, unix.MAP_SHARED) // → mmap
	if err != nil {
		return fmt.Errorf("vektor.dat mmap edilemedi: %w", err)
	}
	eski := d.vektorMmap
	d.vektorMmap = yeni
	if eski != nil {
		if err := unix.Munmap(eski); err != nil { // → munmap: eskisi artık kimse tarafından kullanılmıyor
			return fmt.Errorf("eski vektor.dat eşlemesi kaldırılamadı: %w", err)
		}
	}
	return nil
}

// mmapKapatLocked, eşlemeyi kaldırmaktadır. d.mu yazma kipinde tutulurken
// çağrılmalıdır (Kapat'tan).
func (d *DiskDepo) mmapKapatLocked() error {
	if d.vektorMmap == nil {
		return nil
	}
	eski := d.vektorMmap
	d.vektorMmap = nil
	return unix.Munmap(eski) // → munmap
}

// Ara, sorgu vektörüne en yakın k kaydı skor sırasıyla döndürmektedir. Bütün
// kayıtlar mmap edilmiş vektor.dat üzerinde tek tek gezilip vektor.IcCarpim ile
// skorlanmaktadır (brute-force); en iyi k tanesi vektor.EnIyiK ile seçilip
// metinleri d.indeks ve d.metinDosya.ReadAt (Getir'deki gibi) ile doldurulmaktadır.
//
// d.mu okuma kilidiyle tutulduğu için aynı anda Kaydet'in diske yazma kısmı
// (yazmaMu altında) sürebilmektedir; yalnızca Kaydet'in kısa indeks/mmap
// güncelleme anıyla (yazma kilidi) çakışmamaktadır.
func (d *DiskDepo) Ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	if len(sorgu) != vektor.Boyut {
		return nil, vektor.ErrBoyut
	}
	if k <= 0 {
		return nil, nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.kapali {
		return nil, errDepoKapali
	}

	n := int(d.vektorBoyut / vektorKayitBoyut)
	adaylar := make([]vektor.Sonuc, 0, min(efeAdayKapasite, max(2*k, 16)))
	for i := 0; i < n; i++ {
		r := d.vektorMmap[i*vektorKayitBoyut : (i+1)*vektorKayitBoyut]
		// Kopyalamadan []float32 olarak bakılır: kayıt konumu 8'in katı olduğu için
		// hizalıdır, x86-64/ARM64 little-endian olduğu için biçim de aynıdır.
		v := unsafe.Slice((*float32)(unsafe.Pointer(&r[8])), vektor.Boyut)
		if len(adaylar) == cap(adaylar) {
			adaylar = vektor.EnIyiK(adaylar, k) // dolunca yalnızca en iyi k aday kalır
		}
		adaylar = append(adaylar, vektor.Sonuc{
			ID:   binary.LittleEndian.Uint64(r),
			Skor: vektor.IcCarpim(sorgu, v),
		})
	}
	sonuc := vektor.EnIyiK(adaylar, k)
	for i := range sonuc {
		m, _, err := d.metinOkuKilitli(sonuc[i].ID)
		if err != nil {
			return nil, err
		}
		sonuc[i].Metin = m
	}
	return sonuc, nil
}
