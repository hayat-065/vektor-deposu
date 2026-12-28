package dugum

// disk_ara_test.go — Efe: DiskDepo.Ara'nın (mmap ile arama) testleri.
//
//	go test ./dugum/ -run DiskAra -v
//	go test -race ./dugum/ -run DiskAraEszamanli -v

import (
	"math"
	"math/rand"
	"sync"
	"testing"

	"vektordeposu/vektor"
)

// araRastgele, birim uzunlukta rastgele bir vektör üretir.
func araRastgele(r *rand.Rand) []float32 {
	v := make([]float32, vektor.Boyut)
	var t float64
	for i := range v {
		v[i] = float32(r.NormFloat64())
		t += float64(v[i]) * float64(v[i])
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(t))
	}
	return v
}

// Ara'nın sonuçları, hazır BellekDepo'nunkiyle birebir aynı olmalıdır. 10.000
// kayıt, eşlemenin (1024'ten başlayıp) birkaç kez iki katına çıkmasını ve aday
// listesinin (4096 sınırı) dolup EnIyiK ile budanmasını da zorlamaktadır.
func TestDiskAraBellekDepoIleAyni(t *testing.T) {
	d, r, bellek := depoAc(t, t.TempDir()), rand.New(rand.NewSource(1)), YeniBellekDepo()
	defer kapat(t, d)
	for id := uint64(1); id <= 10000; id++ {
		v := araRastgele(r)
		metin := testMetni(id)
		if err := d.Kaydet(id, metin, vektor.Kodla(v)); err != nil {
			t.Fatalf("Kaydet(%d): %v", id, err)
		}
		bellek.Kaydet(id, metin, vektor.Kodla(v))
	}
	for i := 0; i < 20; i++ {
		q := araRastgele(r)
		beklenen, _ := bellek.Ara(q, 10)
		gelen, err := d.Ara(q, 10)
		if err != nil || len(gelen) != 10 {
			t.Fatalf("sorgu %d: %d sonuç, hata: %v", i, len(gelen), err)
		}
		for j := range beklenen {
			if gelen[j] != beklenen[j] {
				t.Fatalf("sorgu %d, sıra %d: %v geldi, %v bekleniyordu", i, j, gelen[j], beklenen[j])
			}
		}
	}
}

// Boş depo, yanlış boyutlu sorgu ve kapalı depo çökmeye yol açmamalıdır.
func TestDiskAraSinirDurumlari(t *testing.T) {
	d, r := depoAc(t, t.TempDir()), rand.New(rand.NewSource(2))
	q := araRastgele(r)

	if s, err := d.Ara(q, 5); err != nil || len(s) != 0 {
		t.Fatalf("boş depo: %v, %v", s, err)
	}
	if _, err := d.Ara(q[:10], 5); err == nil {
		t.Fatal("yanlış boyutlu sorgu hata vermeliydi")
	}
	if s, err := d.Ara(q, 0); err != nil || s != nil {
		t.Fatalf("k=0: %v, %v", s, err)
	}

	kaydet(t, d, 7, testMetni(7))
	if s, err := d.Ara(q, 5); err != nil || len(s) != 1 || s[0].ID != 7 || s[0].Metin != testMetni(7) {
		t.Fatalf("tek kayıt: %+v, %v", s, err)
	}

	kapat(t, d)
	if _, err := d.Ara(q, 5); err == nil {
		t.Fatal("kapalı depo hata vermeliydi")
	}
}

// Kurtarma sonrası (DiskDepo yeniden açıldığında) Ara, önceki kayıtları görmelidir.
func TestDiskAraYenidenAcilisSonrasi(t *testing.T) {
	klasor, r := t.TempDir(), rand.New(rand.NewSource(4))
	d := depoAc(t, klasor)
	var sonQ []float32
	for id := uint64(1); id <= 50; id++ {
		sonQ = araRastgele(r)
		kaydet(t, d, id, testMetni(id))
		_ = sonQ
	}
	kapat(t, d)

	d2 := depoAc(t, klasor)
	defer kapat(t, d2)
	s, err := d2.Ara(araRastgele(r), 5)
	if err != nil || len(s) != 5 {
		t.Fatalf("yeniden açılış sonrası: %d sonuç, hata: %v", len(s), err)
	}
}

// Ara sürerken Kaydet çağrılabilmelidir (ödevin 5.4 gereksinimi); eşleme
// büyürken de yarış koşulu ya da yazılmamış (sıfır) kayıt okunmamalıdır.
// go test -race ile çalıştırıldığında eşzamanlılık hatalarını da yakalar.
func TestDiskAraEszamanliKaydet(t *testing.T) {
	d, r := depoAc(t, t.TempDir()), rand.New(rand.NewSource(3))
	defer kapat(t, d)
	q := araRastgele(r)

	bitti := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-bitti:
					return
				default:
				}
				s, err := d.Ara(q, 10)
				if err != nil {
					t.Error(err)
					return
				}
				for _, x := range s {
					if x.ID == 0 {
						t.Error("yazılmamış (sıfır) kayıt okundu")
						return
					}
				}
			}
		}()
	}
	for id := uint64(1); id <= 5000; id++ {
		kaydet(t, d, id, testMetni(id))
	}
	close(bitti)
	wg.Wait()
	sayiBekle(t, d, 5000)
	if s, err := d.Ara(q, 6000); err != nil || len(s) != 5000 {
		t.Fatalf("%d sonuç, 5000 bekleniyordu, hata: %v", len(s), err)
	}
}
