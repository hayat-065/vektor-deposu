package dugum

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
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

// TestM1, ödevin M1 ölçümüdür: 1.000.000 vektörde en iyi 10'u aramak, dosyayı
// read ile okuyarak ve mmap ile ne kadar sürüyor? Yalnızca M1_KLASOR verilirse
// çalışır; böylece normal testleri yavaşlatmaz.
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
	yol := filepath.Join(klasor, "m1-vektor.dat")
	if err := m1Uret(yol, adet); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(yol)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sorgu := rastgele(rand.New(rand.NewSource(99)))
	var ilk []vektor.Sonuc // bütün yöntemler aynı sonucu vermelidir

	// Her yöntem bir kez arama yapar. Üçü de aynı ara fonksiyonunu kullanır;
	// fark yalnızca baytların belleğe nasıl geldiğidir.
	oku := func() ([]vektor.Sonuc, error) {
		b := make([]byte, adet*vektorKayit)
		if _, err := io.ReadFull(io.NewSectionReader(f, 0, int64(len(b))), b); err != nil {
			return nil, err
		}
		e := &esleme{veri: b} // mmap değil, sıradan bellek
		e.kayit.Store(adet)
		return e.ara(sorgu, k)
	}
	esleVeAra := func() ([]vektor.Sonuc, error) {
		e, err := acEsleme(f)
		if err != nil {
			return nil, err
		}
		defer e.kapat()
		return e.ara(sorgu, k)
	}

	fmt.Printf("\n%s\n%d vektör, k=%d, %d tekrarın ortalaması\n\n", m1Makine(), adet, k, tekrar)
	fmt.Println("| Önbellek | Yöntem | Ortalama (ms) | En az – en çok (ms) | Çekirdek CPU (ms) | Minor fault | Major fault |")
	fmt.Println("|---|---|---|---|---|---|---|")
	olc := func(onbellek, ad string, soguk bool, is func() ([]vektor.Sonuc, error)) {
		var toplam, enAz, enCok, cekirdek time.Duration
		var minor, major int64
		for i := 0; i < tekrar; i++ {
			debug.FreeOSMemory() // önceki turun belleği geri verilsin, her tur eşit başlasın
			if soguk {
				if err := m1Bosalt(f); err != nil {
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
			toplam += sure
			cekirdek += time.Duration(sonra.Stime.Nano() - once.Stime.Nano())
			if i == 0 || sure < enAz {
				enAz = sure
			}
			enCok = max(enCok, sure)
			minor += int64(sonra.Minflt - once.Minflt)
			major += int64(sonra.Majflt - once.Majflt)
		}
		fmt.Printf("| %s | %s | %d | %d – %d | %d | %d | %d |\n", onbellek, ad,
			(toplam / tekrar).Milliseconds(), enAz.Milliseconds(), enCok.Milliseconds(),
			(cekirdek / tekrar).Milliseconds(), minor/tekrar, major/tekrar)
	}

	// Sıcak: dosya önce bir kez okunur, böylece sayfa önbelleğine yerleşir.
	if _, err := io.Copy(io.Discard, io.NewSectionReader(f, 0, adet*vektorKayit)); err != nil {
		t.Fatal(err)
	}
	olc("sıcak", "read", false, oku)
	olc("sıcak", "mmap (her aramada yeniden)", false, esleVeAra)

	// Düğümün gerçek hâli: eşleme açılışta bir kez kurulur ve açık kalır.
	acik, err := acEsleme(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acik.ara(sorgu, k); err != nil { // ilk dokunuş ölçülmez
		t.Fatal(err)
	}
	olc("sıcak", "mmap (açık duran eşleme)", false, func() ([]vektor.Sonuc, error) { return acik.ara(sorgu, k) })
	acik.kapat() // eşlenmiş sayfalar önbellekten atılamaz

	olc("soğuk", "read", true, oku)
	olc("soğuk", "mmap (her aramada yeniden)", true, esleVeAra)
	fmt.Println()
}

// m1Uret, dosya yoksa (ya da boyutu yanlışsa) rastgele vektörlerle oluşturur.
func m1Uret(yol string, adet int) error {
	if st, err := os.Stat(yol); err == nil && st.Size() == int64(adet)*vektorKayit {
		return nil
	}
	fmt.Println("vektörler üretiliyor (yaklaşık 1,5 GB, yalnızca ilk seferde)...")
	f, err := os.Create(yol)
	if err != nil {
		return err
	}
	defer f.Close()
	w, r := bufio.NewWriterSize(f, 1<<20), rand.New(rand.NewSource(1))
	for id := 1; id <= adet; id++ {
		w.Write(binary.LittleEndian.AppendUint64(nil, uint64(id)))
		w.Write(vektor.Kodla(rastgele(r)))
	}
	if err := w.Flush(); err != nil { // önceki Write hataları da burada döner
		return err
	}
	return f.Sync() // yalnızca diske yazılmış sayfalar önbellekten atılabilir
}

// m1Bosalt, dosyanın sayfalarını önbellekten atar (posix_fadvise DONTNEED = 4).
func m1Bosalt(f *os.File) error {
	if _, _, e := syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, 4, 0, 0); e != 0 {
		return e
	}
	return nil
}

// m1Makine, README'de istenen makine bilgisini döndürür.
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
	return fmt.Sprintf("İşlemci: %s (%d çekirdek), bellek: %s, Linux %s, %s",
		bul("/proc/cpuinfo", "model name"), runtime.NumCPU(), bul("/proc/meminfo", "MemTotal"),
		strings.TrimSpace(string(cekirdek)), runtime.Version())
}
