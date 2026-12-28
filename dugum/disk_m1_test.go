package dugum

// disk_m1_test.go — Efe: M1 ölçümü (1.000.000 vektörde ASK süresi: read ile ve
// mmap ile), gerçek DiskDepo.Ara üzerinden. Yalnızca M1_KLASOR verilirse çalışır.
//
//	M1_KLASOR=/tmp/m1 go test ./dugum/ -run TestM1 -v

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"vektordeposu/vektor"
)

// TestM1, metin.dat ve vektor.dat'ı DOĞRUDAN (Kaydet'i, dolayısıyla fsync'i,
// atlayarak) üretir; yalnızca M1_KLASOR verilen 1.000.000 kayıtlık dosyayı
// hızlıca hazırlamak içindir. Dosyalar hazır olunca gerçek AcDiskDepo ve Ara
// kullanılmaktadır: ölçülen, üretimde çalışacak kodun ta kendisidir.
func TestM1(t *testing.T) {
	klasor := os.Getenv("M1_KLASOR")
	if klasor == "" {
		t.Skip("M1_KLASOR verilmedi")
	}
	const (
		adet   = 1000000
		k      = 10
		tekrar = 5
	)
	if err := m1Uret(klasor, adet); err != nil {
		t.Fatal(err)
	}

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sorgu, _ := vektor.Coz(testVektoru(12345))
	vektorYolu := filepath.Join(klasor, vektorDosyaAdi)
	vf, err := os.Open(vektorYolu)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()

	var ilk []vektor.Sonuc

	oku := func() ([]vektor.Sonuc, error) {
		b := make([]byte, adet*vektorKayitBoyut)
		if _, err := vf.ReadAt(b, 0); err != nil {
			return nil, err
		}
		return araDilimUzerinde(d, b, adet, sorgu, k)
	}
	mmapIleAra := func() ([]vektor.Sonuc, error) { return d.Ara(sorgu, k) }

	fmt.Printf("\n%s\n%d vektör, k=%d, %d tekrarın ortalaması\n\n", m1Makine(), adet, k, tekrar)
	fmt.Println("| Önbellek | Yöntem | Ortalama (ms) | En az – en çok (ms) | Çekirdek CPU (ms) | Minor fault | Major fault |")
	fmt.Println("|---|---|---|---|---|---|---|")

	olc := func(onbellek, ad string, soguk bool, is func() ([]vektor.Sonuc, error)) {
		var toplamSure, enAz, enCok, cekirdek time.Duration
		var minor, major int64
		for i := 0; i < tekrar; i++ {
			debug.FreeOSMemory()
			if soguk {
				if err := m1Bosalt(vf); err != nil {
					t.Fatal(err)
				}
			}
			var once, sonra syscall.Rusage
			syscall.Getrusage(syscall.RUSAGE_SELF, &once)
			basla := time.Now()
			s, err := is()
			sure := time.Since(basla)
			syscall.Getrusage(syscall.RUSAGE_SELF, &sonra)
			if err != nil {
				t.Fatal(err)
			}
			if ilk == nil {
				ilk = s
			}
			if len(s) != k || fmt.Sprint(s) != fmt.Sprint(ilk) {
				t.Fatalf("%s farklı sonuç verdi", ad)
			}
			toplamSure += sure
			cekirdek += time.Duration(sonra.Stime.Nano() - once.Stime.Nano())
			if i == 0 || sure < enAz {
				enAz = sure
			}
			enCok = max(enCok, sure)
			minor += int64(sonra.Minflt - once.Minflt)
			major += int64(sonra.Majflt - once.Majflt)
		}
		fmt.Printf("| %s | %s | %d | %d – %d | %d | %d | %d |\n", onbellek, ad,
			(toplamSure / tekrar).Milliseconds(), enAz.Milliseconds(), enCok.Milliseconds(),
			(cekirdek / tekrar).Milliseconds(), minor/tekrar, major/tekrar)
	}

	olc("sıcak", "read", false, oku)
	olc("sıcak", "mmap (DiskDepo.Ara)", false, mmapIleAra)
	olc("soğuk", "read", true, oku)
	olc("soğuk", "mmap (DiskDepo.Ara)", true, mmapIleAra)
	fmt.Println()
}

// araDilimUzerinde, "read" yönteminin karşılaştırma koluda: tamamen belleğe
// kopyalanmış bir dilim üzerinde Ara ile BİREBİR AYNI tarama ve skorlama
// mantığını uygulamaktadır (yalnızca metinleri DiskDepo'dan değil, bu dosyada
// hiç doldurmamaktadır; M1 arama süresini ölçtüğü için bu fark önemli değildir).
func araDilimUzerinde(d *DiskDepo, veri []byte, n int, sorgu []float32, k int) ([]vektor.Sonuc, error) {
	adaylar := make([]vektor.Sonuc, 0, efeAdayKapasite)
	for i := 0; i < n; i++ {
		r := veri[i*vektorKayitBoyut : (i+1)*vektorKayitBoyut]
		v, err := vektor.Coz(r[8:])
		if err != nil {
			return nil, err
		}
		if len(adaylar) == cap(adaylar) {
			adaylar = vektor.EnIyiK(adaylar, k)
		}
		adaylar = append(adaylar, vektor.Sonuc{
			ID: uint64(r[0]) | uint64(r[1])<<8 | uint64(r[2])<<16 | uint64(r[3])<<24 |
				uint64(r[4])<<32 | uint64(r[5])<<40 | uint64(r[6])<<48 | uint64(r[7])<<56,
			Skor: vektor.IcCarpim(sorgu, v),
		})
	}
	sonuc := vektor.EnIyiK(adaylar, k)
	for i := range sonuc { // Ara ile birebir karşılaştırılabilsin diye metinler de doldurulur
		m, _, err := d.Getir(sonuc[i].ID)
		if err != nil {
			return nil, err
		}
		sonuc[i].Metin = m
	}
	return sonuc, nil
}

// m1Uret, klasörde doğru boyutta dosyalar yoksa metin.dat ve vektor.dat'ı
// Baha'nın gerçek bayt biçimiyle (metinKaydiBayt, vektorKaydiBayt) üretir.
// Kaydet kullanılmaz: 1.000.000 kayıtta 2.000.000 fsync'in süreceği zamanı
// beklememek için. Üretilen dosyalar, AcDiskDepo'nun gerçek tarama/kurtarma
// kodundan geçirilir; ölçülen Ara, üretimde çalışan koddur.
func m1Uret(klasor string, adet int) error {
	vy := filepath.Join(klasor, vektorDosyaAdi)
	if st, err := os.Stat(vy); err == nil && st.Size() == int64(adet)*vektorKayitBoyut {
		return nil // daha önce üretilmiş
	}
	fmt.Println("1.000.000 kayıt üretiliyor (yaklaşık 1,5 GB, yalnızca ilk seferde)...")
	if err := os.MkdirAll(klasor, 0o755); err != nil {
		return err
	}
	mf, err := os.Create(filepath.Join(klasor, metinDosyaAdi))
	if err != nil {
		return err
	}
	defer mf.Close()
	vf, err := os.Create(vy)
	if err != nil {
		return err
	}
	defer vf.Close()

	mw, vw := bufio.NewWriterSize(mf, 1<<20), bufio.NewWriterSize(vf, 1<<20)
	for id := 1; id <= adet; id++ {
		metin := testMetni(uint64(id))
		if _, err := mw.Write(metinKaydiBayt(uint64(id), metin)); err != nil {
			return err
		}
		if _, err := vw.Write(vektorKaydiBayt(uint64(id), testVektoru(uint64(id)))); err != nil {
			return err
		}
	}
	if err := mw.Flush(); err != nil {
		return err
	}
	if err := vw.Flush(); err != nil {
		return err
	}
	if err := mf.Sync(); err != nil {
		return err
	}
	return vf.Sync()
}

// m1Bosalt, dosyanın sayfalarını sayfa önbelleğinden atar
// (posix_fadvise(..., POSIX_FADV_DONTNEED) = fadvise64 çağrısı, sabit kodu 4).
func m1Bosalt(f *os.File) error {
	if _, _, e := syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, 4, 0, 0); e != 0 {
		return e
	}
	return nil
}

// m1Makine, README'nin ölçüm tablosunda istediği makine bilgisini döndürür.
func m1Makine() string {
	bul := func(dosya, anahtar string) string {
		b, _ := os.ReadFile(dosya)
		for _, s := range strings.Split(string(b), "\n") {
			if a, d, ok := strings.Cut(s, ":"); ok && strings.TrimSpace(a) == anahtar {
				return strings.TrimSpace(d)
			}
		}
		return "?"
	}
	cekirdek, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return fmt.Sprintf("İşlemci: %s (%d çekirdek), bellek: %s, çekirdek: %s, %s",
		bul("/proc/cpuinfo", "model name"), runtime.NumCPU(), bul("/proc/meminfo", "MemTotal"),
		strings.TrimSpace(string(cekirdek)), runtime.Version())
}
