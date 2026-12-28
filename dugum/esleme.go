package dugum

import (
	"encoding/binary" // LittleEndian
	"errors"          // New
	"os"              // File
	"sync"            // RWMutex
	"sync/atomic"     // Int64
	"syscall"         // Mmap, Munmap
	"unsafe"          // Slice, Pointer

	"vektordeposu/vektor" // Boyut, Bayt, IcCarpim, EnIyiK, Sonuc
)

const (
	vektorKayit  = 8 + vektor.Bayt // [id: 8 bayt][384 × float32] = 1544 bayt
	ilkKapasite  = 1024            // ilk eşlemenin en az kaç kayıtlık olacağı
	adayKapasite = 4096            // Ara'da biriken aday sayısının üst sınırı
)

var errEslemeKapali = errors.New("vektor.dat eşlemesi kapalı")

// esleme, vektor.dat dosyasının mmap ile belleğe eşlenmiş hâlidir. Dosyaya
// yazmaz; yalnızca okur ve arar. Yazma ve kurtarma disk.go'dadır.
//
// Eşleme bilerek dosyadan büyük tutulmaktadır (en az iki kat). Böylece her yeni
// kayıtta değil, yalnızca kapasite dolduğunda yeniden mmap yapılmaktadır.
// Dosyanın sonundan ötesine dokunmak SIGBUS ile süreci öldürür; bu yüzden arama
// len(veri)'ye değil, kayit sayacına kadar gitmektedir.
type esleme struct {
	f     *os.File
	mu    sync.RWMutex // veri'yi korur: Ara okuma, yeniden mmap/munmap yazma kilidi alır
	veri  []byte       // eşlenmiş bölge
	kayit atomic.Int64 // aranabilecek tam kayıt sayısı
}

// acEsleme, açık vektor.dat dosyasını eşler. Kurtarma bittikten sonra çağrılmalıdır.
func acEsleme(f *os.File) (*esleme, error) {
	e := &esleme{f: f}
	if err := e.esle(ilkKapasite); err != nil {
		return nil, err
	}
	if err := e.yenile(); err != nil {
		e.kapat()
		return nil, err
	}
	return e, nil
}

// yenile, dosyaya eklenen yeni kayıtları aramaya açar. Kaydet, vektor.dat için
// fsync yaptıktan sonra ve kendi yazma kilidini bırakmadan bunu çağırmalıdır.
func (e *esleme) yenile() error {
	st, err := e.f.Stat()
	if err != nil {
		return err
	}
	n := st.Size() / vektorKayit // sondaki yarım kayıt sayılmaz

	e.mu.RLock()
	kapali := e.veri == nil
	sigiyor := n*vektorKayit <= int64(len(e.veri))
	e.mu.RUnlock()
	if kapali {
		return errEslemeKapali
	}
	if !sigiyor {
		if err := e.esle(2 * n); err != nil {
			return err
		}
	}
	e.kayit.Store(n)
	return nil
}

// esle, kapasite kadar kayıtlık yeni bir eşleme kurar ve eskisini kaldırır.
func (e *esleme) esle(kapasite int64) error {
	// Önce yenisi kurulur; mmap başarısız olursa eskisi çalışmaya devam eder.
	yeni, err := syscall.Mmap(int(e.f.Fd()), 0, int(kapasite*vektorKayit), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	e.mu.Lock() // süren aramaların bitmesini bekler
	eski := e.veri
	e.veri = yeni
	e.mu.Unlock()
	if eski != nil {
		return syscall.Munmap(eski) // artık kimse eskisini kullanmıyor
	}
	return nil
}

// ara, bütün kayıtları dolaşıp en yüksek skorlu k tanesini döndürür. Yalnızca ID
// ve Skor doludur; Metin'i DiskDepo.Ara metin.dat'tan okuyup ekler.
func (e *esleme) ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	if len(sorgu) != vektor.Boyut {
		return nil, vektor.ErrBoyut
	}
	if k <= 0 {
		return nil, nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.veri == nil {
		return nil, errEslemeKapali
	}
	n := int(e.kayit.Load())
	adaylar := make([]vektor.Sonuc, 0, max(adayKapasite, 2*k))
	for i := 0; i < n; i++ {
		r := e.veri[i*vektorKayit : (i+1)*vektorKayit]
		// Kopyalamadan []float32 olarak bakılır. Kayıt konumu 8'in katı olduğu için
		// hizalıdır; x86-64 ve ARM64 little-endian olduğu için biçim de aynıdır.
		v := unsafe.Slice((*float32)(unsafe.Pointer(&r[8])), vektor.Boyut)
		if len(adaylar) == cap(adaylar) {
			adaylar = vektor.EnIyiK(adaylar, k) // dolunca yalnızca en iyi k aday kalır
		}
		adaylar = append(adaylar, vektor.Sonuc{
			ID:   binary.LittleEndian.Uint64(r),
			Skor: vektor.IcCarpim(sorgu, v),
		})
	}
	return vektor.EnIyiK(adaylar, k), nil
}

// kapat, süren aramalar bitince eşlemeyi kaldırır. Dosyayı kapatmaz.
func (e *esleme) kapat() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.veri == nil {
		return nil
	}
	eski := e.veri
	e.veri = nil
	return syscall.Munmap(eski)
}
