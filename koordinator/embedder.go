package koordinator

import (
	"errors"  // New, Is
	"fmt"     // Errorf
	"io"      // ReadFull
	"log"     // Printf
	"os"      // Pipe, File, ErrDeadlineExceeded
	"os/exec" // Command, Cmd
	"strings" // Fields, TrimSpace, ContainsAny
	"sync"    // Mutex
	"syscall" // SysProcAttr, SIGKILL
	"time"    // Now, Second, Sleep

	"vektordeposu/vektor" // Bayt
)

// Embedder zaman aşımları (ödev dokümanı, "Embedding").
const (
	EmbedderIstekSuresi  = 5 * time.Second  // bir cümlenin vektörü en geç bu sürede gelmelidir
	EmbedderAcilisSuresi = 60 * time.Second // HAZIR satırı en geç bu sürede gelmelidir
)

var ErrModel = errors.New("MODEL")

// Embedder, embedding modelini koordinatörün çocuk process'i olarak
// çalıştırmakta ve onunla iki pipe üzerinden konuşmaktadır:
//
//	koordinatör ──"metin\n"──▶ [stdin]  embedder
//	koordinatör ◀─1536 bayt─── [stdout] embedder
//
// Model donarsa (5 sn cevap yoksa) SIGKILL ile öldürülüp yeniden başlatılmaktadır.
// Kendiliğinden ölürse de yeniden başlatılmaktadır. Koordinatör öldüğünde çekirdek
// embedder'a SIGKILL göndermektedir (Pdeathsig); geride yetim process kalmamaktadır.
//
// Sistem çağrıları (strace -f ile görülebilir):
//
//	pipe2 × 2, clone/execve (çocuk), write(stdin), read(stdout) × n,
//	kill(pid, SIGKILL), wait4 (zombi kalmasın diye)
type Embedder struct {
	komut []string

	mu      sync.Mutex // istekler sırayla gönderilmektedir: tek model, tek pipe çifti
	cmd     *exec.Cmd
	yaz     *os.File // çocuğun stdin'ine bağlı ucu
	oku     *os.File // çocuğun stdout'una bağlı ucu
	hazir   bool
	kapandi bool
	bitti   chan struct{} // çocuk öldüğünde kapanmaktadır
}

// YeniEmbedder, embedder'ı başlatmaktadır. komut, kume.conf'taki EMBEDDER
// değeridir (ör. "sahte-embedder" ya da "model-embedder").
func YeniEmbedder(komut string) (*Embedder, error) {
	alanlar := strings.Fields(komut)
	if len(alanlar) == 0 {
		return nil, errors.New("EMBEDDER boş")
	}
	e := &Embedder{komut: alanlar}
	e.mu.Lock()
	err := e.baslat()
	e.mu.Unlock()
	return e, err
}

// baslat, e.mu tutulurken çağrılmalıdır.
func (e *Embedder) baslat() error {
	stdinOku, stdinYaz, err := os.Pipe() // → pipe2(...)
	if err != nil {
		return err
	}
	stdoutOku, stdoutYaz, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := exec.Command(e.komut[0], e.komut[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinOku, stdoutYaz, os.Stderr
	// Koordinatör (ebeveyn) ölürse çekirdek çocuğa SIGKILL göndermektedir (prctl PR_SET_PDEATHSIG).
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil { // → clone (CLONE_VFORK|CLONE_PIDFD) + execve
		return fmt.Errorf("embedder başlatılamadı (%s): %w", e.komut[0], err)
	}
	// Çocuğa verilen uçlar ebeveynde kapatılmaktadır. Kapatılmasaydı, çocuk öldüğünde
	// stdout'tan okuyan taraf EOF görmezdi (yazma ucu hâlâ açık olurdu).
	stdinOku.Close()
	stdoutYaz.Close()
	e.cmd, e.yaz, e.oku, e.hazir = cmd, stdinYaz, stdoutOku, false
	e.bitti = make(chan struct{})

	// Çocuğun ölümü beklenmektedir (Go 1.23+ Linux'ta waitid(P_PIDFD), eskilerde wait4);
	// böylece zombi kalmamaktadır.
	bitti := e.bitti
	go func() {
		durum := cmd.Wait()
		log.Printf("embedder (pid %d) sonlandı: %v", cmd.Process.Pid, durum)
		close(bitti)
		e.arkadaBaslat()
	}()

	// Açılış satırı: "HAZIR 384\n". Bayt bayt okunmaktadır; satırdan fazlası
	// okunursa ilk vektörün baytları kaybolurdu.
	e.oku.SetReadDeadline(time.Now().Add(EmbedderAcilisSuresi))
	var satir []byte
	b := make([]byte, 1)
	for {
		if _, err := e.oku.Read(b); err != nil {
			e.oldur()
			return fmt.Errorf("embedder HAZIR demedi: %w", err)
		}
		if b[0] == '\n' {
			break
		}
		satir = append(satir, b[0])
	}
	if strings.TrimSpace(string(satir)) != "HAZIR 384" {
		e.oldur()
		return fmt.Errorf("embedder beklenmeyen açılış satırı: %q", satir)
	}
	e.hazir = true
	log.Printf("embedder hazır (pid %d): %s", cmd.Process.Pid, strings.Join(e.komut, " "))
	return nil
}

// oldur, çocuğu SIGKILL ile öldürmekte ve bitmesini beklemektedir. e.mu tutulurken çağrılmalıdır.
func (e *Embedder) oldur() {
	if e.cmd != nil && e.cmd.Process != nil {
		e.cmd.Process.Kill() // → pidfd_send_signal(pidfd, SIGKILL); eski Go/çekirdekte kill(pid, SIGKILL)
		<-e.bitti
	}
	e.yaz.Close()
	e.oku.Close()
	e.hazir = false
}

// Vektor, metnin 1536 baytlık vektörünü döndürmektedir. Model 5 saniyede cevap
// vermezse ya da ölmüşse ErrModel dönmekte ve model arka planda yeniden
// başlatılmaktadır.
func (e *Embedder) Vektor(metin string) ([]byte, error) {
	if strings.ContainsAny(metin, "\r\n") {
		return nil, ErrGecersiz
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	select {
	case <-e.bitti: // çocuk kendiliğinden ölmüş
		e.hazir = false
	default:
	}
	if !e.hazir {
		e.yenidenBaslat()
		if !e.hazir {
			return nil, ErrModel
		}
	}

	sonTarih := time.Now().Add(EmbedderIstekSuresi)
	e.yaz.SetWriteDeadline(sonTarih)
	if _, err := e.yaz.Write([]byte(metin + "\n")); err != nil { // → write(stdin, ...)
		log.Printf("embedder'a yazılamadı: %v", err) // ölü çocukta: EPIPE
		e.oldur()
		return nil, ErrModel
	}
	// Pipe'tan tek bir read(2) çağrısı 1536 baytın hepsini döndürmeyebilir;
	// io.ReadFull, 1536 bayt tamamlanana kadar read'i tekrarlamaktadır.
	e.oku.SetReadDeadline(sonTarih)
	v := make([]byte, vektor.Bayt)
	if _, err := io.ReadFull(e.oku, v); err != nil { // → read(stdout, ...) × n
		if errors.Is(err, os.ErrDeadlineExceeded) {
			log.Printf("embedder %v içinde cevap vermedi, SIGKILL ile öldürülüyor", EmbedderIstekSuresi)
		} else {
			log.Printf("embedder'dan okunamadı: %v", err)
		}
		e.oldur()
		return nil, ErrModel
	}
	return v, nil
}

// arkadaBaslat, ölen embedder'ı arka planda yeniden başlatmaktadır. Başlatma
// sürerken gelen istekler kilitte beklemektedir.
func (e *Embedder) arkadaBaslat() {
	go func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.kapandi {
			return
		}
		select {
		case <-e.bitti: // şu anki embedder ölü
		default:
			if e.hazir {
				return // bu arada başka biri yeniden başlatmış
			}
		}
		e.yenidenBaslat()
	}()
}

// yenidenBaslat, e.mu tutulurken çağrılmalıdır.
func (e *Embedder) yenidenBaslat() {
	if e.cmd != nil {
		e.oldur()
	}
	log.Printf("embedder yeniden başlatılıyor")
	if err := e.baslat(); err != nil {
		log.Printf("embedder başlatılamadı: %v", err)
		time.Sleep(time.Second)
	}
}

// Kapat, embedder'ın stdin'ini kapatmaktadır; embedder EOF görüp çıkmaktadır.
func (e *Embedder) Kapat() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.kapandi = true
	e.yaz.Close()
	select {
	case <-e.bitti:
	case <-time.After(2 * time.Second):
		e.oldur()
	}
}
