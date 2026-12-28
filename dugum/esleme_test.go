package dugum

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"vektordeposu/vektor"
)

// rastgele, birim uzunlukta rastgele bir vektör üretir.
func rastgele(r *rand.Rand) []float32 {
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

// ekle, Baha'nın Kaydet'inin yapacağı gibi dosyanın sonuna bir vektör kaydı yazar.
func ekle(t *testing.T, f *os.File, id uint64, v []float32) {
	t.Helper()
	b := binary.LittleEndian.AppendUint64(nil, id)
	if _, err := f.Write(append(b, vektor.Kodla(v)...)); err != nil {
		t.Fatal(err)
	}
}

func testDosyasi(t *testing.T) *os.File {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "vektor.dat"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// Sonuçlar, hazır BellekDepo'nun sonuçlarıyla aynı olmalıdır. 10.000 kayıt hem
// eşlemeyi birkaç kez büyütür hem de aday listesini doldurur.
func TestEslemeBellekDepoIleAyni(t *testing.T) {
	f, r, bellek := testDosyasi(t), rand.New(rand.NewSource(1)), YeniBellekDepo()
	e, err := acEsleme(f)
	if err != nil {
		t.Fatal(err)
	}
	defer e.kapat()
	for id := uint64(1); id <= 10000; id++ {
		v := rastgele(r)
		ekle(t, f, id, v)
		if err := e.yenile(); err != nil {
			t.Fatal(err)
		}
		bellek.Kaydet(id, "", vektor.Kodla(v))
	}
	for i := 0; i < 20; i++ {
		q := rastgele(r)
		beklenen, _ := bellek.Ara(q, 10)
		gelen, err := e.ara(q, 10)
		if err != nil || len(gelen) != 10 {
			t.Fatalf("%d sonuç, hata: %v", len(gelen), err)
		}
		for j := range beklenen {
			if gelen[j] != beklenen[j] {
				t.Fatalf("sorgu %d, sıra %d: %v geldi, %v bekleniyordu", i, j, gelen[j], beklenen[j])
			}
		}
	}
}

// Boş dosya, yarım son kayıt, yanlış boyut ve kapalı eşleme çökmeye yol açmamalıdır.
func TestEslemeSinirDurumlari(t *testing.T) {
	f, r := testDosyasi(t), rand.New(rand.NewSource(2))
	e, err := acEsleme(f)
	if err != nil {
		t.Fatal(err)
	}
	q := rastgele(r)
	if s, err := e.ara(q, 5); err != nil || len(s) != 0 {
		t.Fatalf("boş dosya: %v, %v", s, err)
	}
	ekle(t, f, 7, q)
	f.Write(make([]byte, 100)) // yarım kayıt
	if err := e.yenile(); err != nil {
		t.Fatal(err)
	}
	if s, err := e.ara(q, 5); err != nil || len(s) != 1 || s[0].ID != 7 {
		t.Fatalf("yarım kayıt: %v, %v", s, err)
	}
	if _, err := e.ara(q[:10], 5); err == nil {
		t.Fatal("yanlış boyutlu sorgu hata vermeliydi")
	}
	e.kapat()
	if _, err := e.ara(q, 5); err == nil {
		t.Fatal("kapalı eşleme hata vermeliydi")
	}
}

// Aramalar sürerken kayıt eklenir ve eşleme büyür.
func TestEslemeEszamanli(t *testing.T) {
	f, r := testDosyasi(t), rand.New(rand.NewSource(3))
	e, err := acEsleme(f)
	if err != nil {
		t.Fatal(err)
	}
	defer e.kapat()
	q := rastgele(r)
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
				s, err := e.ara(q, 10)
				if err != nil {
					t.Error(err)
					return
				}
				for _, x := range s {
					if x.ID == 0 { // yazılmamış (sıfır dolu) bölge okunmuş demektir
						t.Error("yazılmamış kayıt okundu")
						return
					}
				}
			}
		}()
	}
	for id := uint64(1); id <= 5000; id++ {
		ekle(t, f, id, rastgele(r))
		if err := e.yenile(); err != nil {
			t.Error(err)
			break
		}
	}
	close(bitti)
	wg.Wait()
	if s, _ := e.ara(q, 6000); len(s) != 5000 {
		t.Errorf("%d kayıt bulundu, 5000 bekleniyordu", len(s))
	}
}
