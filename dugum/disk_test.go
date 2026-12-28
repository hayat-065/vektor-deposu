package dugum

// disk_test.go — Baha: DiskDepo'nun yazma, okuma, çökme kurtarma, eşzamanlılık
// testleri ve M2 ölçümü (fsync açık / kapalı saniyedeki Kaydet sayısı).
//
// Çalıştırma (Linux / go-baslangic ortamında, repo kökünde):
//
//	go test ./dugum/ -run Disk -v                 # bütün DiskDepo testleri
//	go test -race ./dugum/ -run DiskEszamanli -v  # eşzamanlılık testi, yarış dedektörüyle
//	go test ./dugum/ -run DiskM2 -v               # M2 ölçümü (tablo basar)
//	go test ./dugum/ -run '^$' -bench DiskKaydet -benchtime 2000x   # M2, benchmark biçiminde
//
// Docker ile (kümeyi kurmadan, şablon imajında):
//
//	docker run --rm -v "$PWD":/src -w /src ghcr.io/omu-ceng-research/sysprog-go:latest \
//	    go test -race ./dugum/ -run Disk -v

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vektordeposu/vektor"
)

// ─────────────────────────────────────────────────────────────── yardımcılar

// testVektoru, tohuma göre deterministik bir 1536 baytlık vektör üretmektedir.
func testVektoru(tohum uint64) []byte {
	v := make([]float32, vektor.Boyut)
	for i := range v {
		v[i] = float32((tohum*31+uint64(i)*7)%97) / 97
	}
	return vektor.Kodla(v)
}

func testMetni(id uint64) string {
	return fmt.Sprintf("Kayıt %d: Draven taş kuleden kırk düğümlü beyaz kuşağı çalıp kaçtı.", id)
}

// metinKaydiBayt, metin.dat'taki bir kaydın beklenen bayt dizisini üretmektedir.
func metinKaydiBayt(id uint64, metin string) []byte {
	b := make([]byte, metinBaslikBoyut+len(metin))
	binary.LittleEndian.PutUint64(b[0:8], id)
	binary.LittleEndian.PutUint32(b[8:12], uint32(len(metin)))
	binary.LittleEndian.PutUint32(b[12:16], crc32.ChecksumIEEE([]byte(metin)))
	copy(b[16:], metin)
	return b
}

// vektorKaydiBayt, vektor.dat'taki bir kaydın beklenen bayt dizisini üretmektedir.
func vektorKaydiBayt(id uint64, v []byte) []byte {
	b := make([]byte, vektorKayitBoyut)
	binary.LittleEndian.PutUint64(b[0:8], id)
	copy(b[8:], v)
	return b
}

func depoAc(t testing.TB, klasor string) *DiskDepo {
	t.Helper()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo(%s): %v", klasor, err)
	}
	return d
}

func kaydet(t testing.TB, d *DiskDepo, id uint64, metin string) {
	t.Helper()
	if err := d.Kaydet(id, metin, testVektoru(id)); err != nil {
		t.Fatalf("Kaydet(%d): %v", id, err)
	}
}

func kapat(t testing.TB, d *DiskDepo) {
	t.Helper()
	if err := d.Kapat(); err != nil {
		t.Fatalf("Kapat: %v", err)
	}
}

func boyut(t testing.TB, yol string) int64 {
	t.Helper()
	st, err := os.Stat(yol)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// hamEkle, dosyanın sonuna DiskDepo'yu kullanmadan bayt ekler: kill -9 anında
// yarım kalmış bir write'ı ya da diske inmiş ama onaylanmamış bir kaydı taklit eder.
func hamEkle(t testing.TB, yol string, b []byte) {
	t.Helper()
	f, err := os.OpenFile(yol, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// baytBoz, dosyanın verilen ofsetindeki baytı değiştirir (bit çürümesi / bozuk sektör).
func baytBoz(t testing.TB, yol string, ofset int64) {
	t.Helper()
	b, err := os.ReadFile(yol)
	if err != nil {
		t.Fatal(err)
	}
	b[ofset] ^= 0xFF
	if err := os.WriteFile(yol, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func getirBekle(t testing.TB, d *DiskDepo, id uint64, beklenen string) {
	t.Helper()
	m, ok, err := d.Getir(id)
	if err != nil {
		t.Fatalf("Getir(%d): %v", id, err)
	}
	if !ok {
		t.Fatalf("Getir(%d): bulunamadı, %q bekleniyordu", id, beklenen)
	}
	if m != beklenen {
		t.Fatalf("Getir(%d) = %q, %q bekleniyordu", id, m, beklenen)
	}
}

func yokBekle(t testing.TB, d *DiskDepo, id uint64) {
	t.Helper()
	if m, ok, err := d.Getir(id); err != nil || ok {
		t.Fatalf("Getir(%d) = (%q, %v, %v); kayıt OLMAMALIYDI", id, m, ok, err)
	}
}

func sayiBekle(t testing.TB, d *DiskDepo, n int) {
	t.Helper()
	if s := d.Sayi(); s != n {
		t.Fatalf("Sayi() = %d, %d bekleniyordu", s, n)
	}
}

// boyutlarBekle, iki dosyanın da tam olarak verilen kayıtları içerdiğini denetler.
func boyutlarBekle(t testing.TB, klasor string, metinler map[uint64]string, ids []uint64) {
	t.Helper()
	var metinBoy int64
	for _, id := range ids {
		metinBoy += int64(metinBaslikBoyut + len(metinler[id]))
	}
	if b := boyut(t, filepath.Join(klasor, metinDosyaAdi)); b != metinBoy {
		t.Fatalf("metin.dat = %d bayt, %d bekleniyordu", b, metinBoy)
	}
	if b := boyut(t, filepath.Join(klasor, vektorDosyaAdi)); b != int64(len(ids))*vektorKayitBoyut {
		t.Fatalf("vektor.dat = %d bayt, %d bekleniyordu", b, int64(len(ids))*vektorKayitBoyut)
	}
}

// ucKayitliDepo, 1, 2, 3 id'li üç kayıt yazıp depoyu kapatır.
func ucKayitliDepo(t *testing.T) (klasor string, metinler map[uint64]string) {
	t.Helper()
	klasor = t.TempDir()
	metinler = map[uint64]string{}
	d := depoAc(t, klasor)
	for id := uint64(1); id <= 3; id++ {
		metinler[id] = testMetni(id)
		kaydet(t, d, id, metinler[id])
	}
	kapat(t, d)
	return klasor, metinler
}

// ─────────────────────────────────────────────────────────────── normal işleyiş

func TestDiskBosDepo(t *testing.T) {
	klasor := filepath.Join(t.TempDir(), "alt", "dugum-1") // klasör yoksa oluşturulmalı
	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 0)
	yokBekle(t, d, 42)
	for _, ad := range []string{metinDosyaAdi, vektorDosyaAdi} {
		if b := boyut(t, filepath.Join(klasor, ad)); b != 0 {
			t.Fatalf("%s boş olmalıydı, %d bayt", ad, b)
		}
	}
	if !d.fsyncEt {
		t.Fatal("AcDiskDepo fsyncEt=true ile açmalıdır")
	}
}

func TestDiskKaydetGetirSayi(t *testing.T) {
	d := depoAc(t, t.TempDir())
	defer kapat(t, d)
	metinler := map[uint64]string{
		1:          "Edric Holt'un atının adı Fırtına idi.",
		2:          "Yolculuk on dört gün sürdü.",
		1 << 63:    "Çok büyük id de (uint64) çalışmalıdır.",
		0:          "Sıfır da geçerli bir id'dir.",
		1234567890: strings.Repeat("ğüşiöç", 300), // çok baytlı UTF-8, 3600 bayt
	}
	for id, m := range metinler {
		if err := d.Kaydet(id, m, testVektoru(id)); err != nil {
			t.Fatalf("Kaydet(%d): %v", id, err)
		}
	}
	sayiBekle(t, d, len(metinler))
	for id, m := range metinler {
		getirBekle(t, d, id, m)
	}
	yokBekle(t, d, 3)
}

func TestDiskDosyaBicimi(t *testing.T) {
	klasor := t.TempDir()
	d := depoAc(t, klasor)
	v := testVektoru(7)
	if err := d.Kaydet(7, "merhaba dünya", v); err != nil {
		t.Fatal(err)
	}
	if err := d.Kaydet(8, "ikinci", testVektoru(8)); err != nil {
		t.Fatal(err)
	}
	kapat(t, d)

	metinDat, _ := os.ReadFile(filepath.Join(klasor, metinDosyaAdi))
	beklenen := append(metinKaydiBayt(7, "merhaba dünya"), metinKaydiBayt(8, "ikinci")...)
	if !bytes.Equal(metinDat, beklenen) {
		t.Fatalf("metin.dat bayt düzeni yanlış:\n  var:     % x\n  beklenen: % x", metinDat, beklenen)
	}
	vektorDat, _ := os.ReadFile(filepath.Join(klasor, vektorDosyaAdi))
	beklenen = append(vektorKaydiBayt(7, v), vektorKaydiBayt(8, testVektoru(8))...)
	if !bytes.Equal(vektorDat, beklenen) {
		t.Fatal("vektor.dat bayt düzeni yanlış")
	}
	if len(vektorDat) != 2*1544 {
		t.Fatalf("vektor.dat kaydı 1544 bayt olmalıdır: %d", len(vektorDat))
	}
}

func TestDiskIdempotent(t *testing.T) {
	klasor := t.TempDir()
	d := depoAc(t, klasor)
	defer kapat(t, d)
	kaydet(t, d, 5, "ilk metin")
	mb := boyut(t, filepath.Join(klasor, metinDosyaAdi))
	vb := boyut(t, filepath.Join(klasor, vektorDosyaAdi))

	// Aynı id ikinci kez (koordinatörün zaman aşımından sonra tekrar denemesi).
	if err := d.Kaydet(5, "BAŞKA metin", testVektoru(99)); err != nil {
		t.Fatalf("aynı id ikinci kez: %v (nil bekleniyordu)", err)
	}
	if boyut(t, filepath.Join(klasor, metinDosyaAdi)) != mb || boyut(t, filepath.Join(klasor, vektorDosyaAdi)) != vb {
		t.Fatal("aynı id ikinci kez geldiğinde diske hiçbir şey yazılmamalıydı")
	}
	getirBekle(t, d, 5, "ilk metin")
	sayiBekle(t, d, 1)
}

func TestDiskGecersizGirdi(t *testing.T) {
	klasor := t.TempDir()
	d := depoAc(t, klasor)
	defer kapat(t, d)
	if err := d.Kaydet(1, "metin", make([]byte, 100)); err == nil {
		t.Fatal("1536 bayttan farklı vektör hata vermeliydi")
	}
	if err := d.Kaydet(1, "metin", make([]byte, 1537)); err == nil {
		t.Fatal("1537 baytlık vektör hata vermeliydi")
	}
	if err := d.Kaydet(1, "", testVektoru(1)); err == nil {
		t.Fatal("boş metin hata vermeliydi")
	}
	if err := d.Kaydet(1, strings.Repeat("a", maksMetinBayt+1), testVektoru(1)); err == nil {
		t.Fatal("4096 bayttan uzun metin hata vermeliydi")
	}
	sayiBekle(t, d, 0)
	if boyut(t, filepath.Join(klasor, metinDosyaAdi)) != 0 || boyut(t, filepath.Join(klasor, vektorDosyaAdi)) != 0 {
		t.Fatal("geçersiz girdide diske yazılmamalıydı")
	}
	// Sınırdaki metin (tam 4096 bayt) kabul edilmeli ve yeniden açılışta okunabilmeli.
	sinir := strings.Repeat("b", maksMetinBayt)
	kaydet(t, d, 2, sinir)
	getirBekle(t, d, 2, sinir)
}

func TestDiskYenidenAcmaKalicilik(t *testing.T) {
	klasor := t.TempDir()
	metinler := map[uint64]string{}
	var ids []uint64
	d := depoAc(t, klasor)
	for id := uint64(100); id < 150; id++ {
		metinler[id] = testMetni(id)
		ids = append(ids, id)
		kaydet(t, d, id, metinler[id])
	}
	kapat(t, d)

	d = depoAc(t, klasor)
	sayiBekle(t, d, 50)
	for _, id := range ids {
		getirBekle(t, d, id, metinler[id])
	}
	// Yeniden açılıştan SONRA eklenen kayıtların ofsetleri de doğru olmalı.
	for id := uint64(150); id < 160; id++ {
		metinler[id] = testMetni(id) + " (yeniden açılıştan sonra)"
		ids = append(ids, id)
		kaydet(t, d, id, metinler[id])
	}
	kaydet(t, d, 100, "idempotent: yeniden açılıştan sonra da yazılmamalı")
	kapat(t, d)

	d = depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 60)
	for _, id := range ids {
		getirBekle(t, d, id, metinler[id])
	}
	boyutlarBekle(t, klasor, metinler, ids)
}

func TestDiskKapat(t *testing.T) {
	d := depoAc(t, t.TempDir())
	kaydet(t, d, 1, "bir")
	kapat(t, d)
	if err := d.Kaydet(2, "iki", testVektoru(2)); err == nil {
		t.Fatal("Kapat'tan sonra Kaydet hata vermeliydi")
	}
	if _, _, err := d.Getir(1); err == nil {
		t.Fatal("Kapat'tan sonra Getir hata vermeliydi")
	}
	if err := d.Kapat(); err != nil {
		t.Fatalf("ikinci Kapat nil dönmeliydi: %v", err)
	}
}

func TestDiskAraIskelet(t *testing.T) {
	d := depoAc(t, t.TempDir())
	defer kapat(t, d)
	if _, err := d.Ara(make([]float32, vektor.Boyut), 5); err != ErrYapilmadi {
		t.Fatalf("Ara henüz Efe tarafından yazılmadı; ErrYapilmadi bekleniyordu, %v geldi", err)
	}
}

// ─────────────────────────────────────────────────────────────── çökme kurtarma

// Son kaydın metni bozulmuş (CRC uyuşmuyor): o kayıt metin.dat'tan kesilmeli,
// vektor.dat'taki yetim vektörü de hizalamada kesilmelidir.
func TestDiskKurtarmaBozukCRC(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	metinYol := filepath.Join(klasor, metinDosyaAdi)
	baytBoz(t, metinYol, boyut(t, metinYol)-1) // 3. kaydın son baytı

	d := depoAc(t, klasor)
	sayiBekle(t, d, 2)
	getirBekle(t, d, 1, metinler[1])
	getirBekle(t, d, 2, metinler[2])
	yokBekle(t, d, 3)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2})

	// Kesilen kayıt yeniden gelebilmeli (idempotent tuzağına düşmeden) ve kalıcı olmalı.
	kaydet(t, d, 3, metinler[3])
	kapat(t, d)
	d = depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 3)
	getirBekle(t, d, 3, metinler[3])
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
}

// Bozulma başlıkta (crc alanında) olursa da kayıt geçersiz sayılmalıdır.
func TestDiskKurtarmaBozukBaslik(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	ilkIki := int64(2*metinBaslikBoyut + len(metinler[1]) + len(metinler[2]))
	baytBoz(t, filepath.Join(klasor, metinDosyaAdi), ilkIki+12) // 3. kaydın crc32 alanı

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 2)
	yokBekle(t, d, 3)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2})
}

// Ortadaki bir kayıt bozuksa tarama orada durur; sonrası kesilir. (kill -9 yalnızca
// dosyanın SONUNU yarım bırakabildiği için bu durum çökmeyle oluşmaz; bit çürümesi
// gibi bir donanım hatasında olur. Kaybolan kayıtların R=2 kopyası diğer düğümdedir.)
func TestDiskKurtarmaOrtadaBozukKayit(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	ilk := int64(metinBaslikBoyut + len(metinler[1]))
	baytBoz(t, filepath.Join(klasor, metinDosyaAdi), ilk+metinBaslikBoyut+3) // 2. kaydın metni

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 1)
	getirBekle(t, d, 1, metinler[1])
	yokBekle(t, d, 2)
	yokBekle(t, d, 3)
	boyutlarBekle(t, klasor, metinler, []uint64{1})
}

// metin.dat'a yazılırken kill -9: başlık tam, metnin yalnızca bir kısmı yazılmış.
func TestDiskKurtarmaYarimMetinKaydi(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	yarim := metinKaydiBayt(4, "bu kayıt yazılırken süreç öldürüldü")
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), yarim[:metinBaslikBoyut+10])

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 3)
	yokBekle(t, d, 4)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
	for id := uint64(1); id <= 3; id++ {
		getirBekle(t, d, id, metinler[id])
	}
}

// Başlığın kendisi bile tamamlanmamış (16 bayttan az).
func TestDiskKurtarmaYarimBaslik(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), metinKaydiBayt(4, "x")[:7])

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 3)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
}

// Dosyanın sonunda sıfırlarla dolu bir alan (ör. dosya sistemi çökmesi sonrası).
// id=0, uzunluk=0, crc=0 geçerli kayıt sanılmamalıdır.
func TestDiskKurtarmaSifirlaDoluSon(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), make([]byte, 64))
	hamEkle(t, filepath.Join(klasor, vektorDosyaAdi), make([]byte, vektorKayitBoyut))

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 3)
	yokBekle(t, d, 0)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
}

// metin.dat tamam ve fsync'li, vektor.dat'a yazılırken kill -9: vektör yarım.
// Yarım vektör kesilir (1544'ün katına), ardından hizalamada metin.dat'taki
// vektörsüz kayıt da kesilir.
func TestDiskKurtarmaYarimVektorKaydi(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), metinKaydiBayt(4, testMetni(4)))
	hamEkle(t, filepath.Join(klasor, vektorDosyaAdi), vektorKaydiBayt(4, testVektoru(4))[:700])

	d := depoAc(t, klasor)
	sayiBekle(t, d, 3)
	yokBekle(t, d, 4)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})

	// Koordinatör onay alamadığı için aynı kaydı tekrar gönderir; bu kez tam yazılmalı.
	metinler[4] = testMetni(4)
	kaydet(t, d, 4, metinler[4])
	kapat(t, d)
	d = depoAc(t, klasor)
	defer kapat(t, d)
	getirBekle(t, d, 4, metinler[4])
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3, 4})
}

// Kayıt sayısı uyumsuzluğu, Durum A: metin.dat'ta 4, vektor.dat'ta 3 kayıt
// (metin.dat fsync'inden sonra, vektor.dat write'ından önce kill -9).
func TestDiskKurtarmaMetinFazla(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), metinKaydiBayt(4, "onaylanmamış kayıt"))

	d := depoAc(t, klasor)
	sayiBekle(t, d, 3)
	yokBekle(t, d, 4) // indekse alınmamalı
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})

	// Aynı id tekrar gelince "zaten var" denmemeli; gerçekten yazılmalı.
	metinler[4] = "koordinatörün tekrar gönderdiği kayıt"
	kaydet(t, d, 4, metinler[4])
	getirBekle(t, d, 4, metinler[4])
	kapat(t, d)
	d = depoAc(t, klasor)
	defer kapat(t, d)
	getirBekle(t, d, 4, metinler[4])
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3, 4})
}

// Kayıt sayısı uyumsuzluğu, Durum B: vektor.dat'ta metni olmayan yetim bir vektör.
func TestDiskKurtarmaVektorFazla(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, vektorDosyaAdi), vektorKaydiBayt(99, testVektoru(99)))

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 3)
	yokBekle(t, d, 99)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
}

// Kayıt sayıları aynı ama son kayıtların id'leri farklı: metin [1,2,3], vektör [1,2,7].
// Ortak geçerli önek 2'dir; iki dosya da 2 kayda kesilmelidir.
func TestDiskKurtarmaIDUyumsuz(t *testing.T) {
	klasor := t.TempDir()
	metinler := map[uint64]string{1: "bir", 2: "iki", 3: "üç"}
	var m, v []byte
	for _, id := range []uint64{1, 2, 3} {
		m = append(m, metinKaydiBayt(id, metinler[id])...)
	}
	for _, id := range []uint64{1, 2, 7} {
		v = append(v, vektorKaydiBayt(id, testVektoru(id))...)
	}
	os.WriteFile(filepath.Join(klasor, metinDosyaAdi), m, 0o644)
	os.WriteFile(filepath.Join(klasor, vektorDosyaAdi), v, 0o644)

	d := depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, 2)
	getirBekle(t, d, 1, "bir")
	getirBekle(t, d, 2, "iki")
	yokBekle(t, d, 3)
	boyutlarBekle(t, klasor, metinler, []uint64{1, 2})
}

// Birden çok çökme üst üste: her açılışta kurtarma idempotent olmalı (ikinci açılış
// hiçbir şeyi kesmemeli).
func TestDiskKurtarmaTekrarlananAcilis(t *testing.T) {
	klasor, metinler := ucKayitliDepo(t)
	hamEkle(t, filepath.Join(klasor, metinDosyaAdi), metinKaydiBayt(4, "yarım")[:20])
	hamEkle(t, filepath.Join(klasor, vektorDosyaAdi), make([]byte, 100))
	for i := 0; i < 3; i++ {
		d := depoAc(t, klasor)
		sayiBekle(t, d, 3)
		kapat(t, d)
		boyutlarBekle(t, klasor, metinler, []uint64{1, 2, 3})
	}
}

// ─────────────────────────────────────────────────────────────── eşzamanlılık

// Eşzamanlı Kaydet + Getir + Sayi. "go test -race" ile çalıştırılmalıdır.
func TestDiskEszamanliKaydetGetir(t *testing.T) {
	const yazar, kayitBasina, okuyucu = 8, 25, 4
	klasor := t.TempDir()
	d := depoAc(t, klasor)

	var yazanlar, okuyanlar sync.WaitGroup
	bitti := make(chan struct{})
	hatalar := make(chan error, 64)

	for y := 0; y < yazar; y++ {
		yazanlar.Add(1)
		go func(y int) {
			defer yazanlar.Done()
			for i := 0; i < kayitBasina; i++ {
				id := uint64(y*1000 + i)
				if err := d.Kaydet(id, testMetni(id), testVektoru(id)); err != nil {
					hatalar <- fmt.Errorf("Kaydet(%d): %w", id, err)
					return
				}
				// Kaydet nil döndüyse kayıt HEMEN okunabilir olmalıdır.
				if m, ok, err := d.Getir(id); err != nil || !ok || m != testMetni(id) {
					hatalar <- fmt.Errorf("yazıldıktan hemen sonra Getir(%d) = %q %v %v", id, m, ok, err)
					return
				}
			}
		}(y)
	}
	for o := 0; o < okuyucu; o++ {
		okuyanlar.Add(1)
		go func(o int) {
			defer okuyanlar.Done()
			for i := 0; ; i++ {
				select {
				case <-bitti:
					return
				default:
				}
				id := uint64((i%yazar)*1000 + i%kayitBasina)
				m, ok, err := d.Getir(id)
				if err != nil {
					hatalar <- fmt.Errorf("Getir(%d): %w", id, err)
					return
				}
				if ok && m != testMetni(id) { // henüz yazılmamış olabilir; yazıldıysa doğru olmalı
					hatalar <- fmt.Errorf("Getir(%d) yanlış metin: %q", id, m)
					return
				}
				if s := d.Sayi(); s < 0 || s > yazar*kayitBasina {
					hatalar <- fmt.Errorf("Sayi() = %d", s)
					return
				}
			}
		}(o)
	}
	yazanlar.Wait()
	close(bitti)
	okuyanlar.Wait()
	close(hatalar)
	for err := range hatalar {
		t.Error(err)
	}
	sayiBekle(t, d, yazar*kayitBasina)
	kapat(t, d)

	// Yeniden açılışta dosyalar tutarlı olmalı: hiçbir şey kesilmemeli, hepsi okunmalı.
	d = depoAc(t, klasor)
	defer kapat(t, d)
	sayiBekle(t, d, yazar*kayitBasina)
	for y := 0; y < yazar; y++ {
		for i := 0; i < kayitBasina; i++ {
			id := uint64(y*1000 + i)
			getirBekle(t, d, id, testMetni(id))
		}
	}
	if boyut(t, filepath.Join(klasor, vektorDosyaAdi)) != int64(yazar*kayitBasina)*vektorKayitBoyut {
		t.Fatal("vektor.dat boyutu kayıt sayısıyla uyuşmuyor")
	}
}

// Aynı id için eşzamanlı Kaydet: hepsi nil dönmeli, diske yalnızca bir kez yazılmalı.
func TestDiskEszamanliAyniID(t *testing.T) {
	klasor := t.TempDir()
	d := depoAc(t, klasor)
	defer kapat(t, d)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			if err := d.Kaydet(77, "aynı id, goroutine "+strconv.Itoa(g), testVektoru(77)); err != nil {
				t.Errorf("Kaydet: %v", err)
			}
		}(g)
	}
	wg.Wait()
	sayiBekle(t, d, 1)
	if b := boyut(t, filepath.Join(klasor, vektorDosyaAdi)); b != vektorKayitBoyut {
		t.Fatalf("vektor.dat = %d bayt; aynı id yalnızca bir kez yazılmalıydı", b)
	}
}

// ─────────────────────────────────────────────────────────────── M2 ölçümü

// m2Olc, fsyncEt değeriyle yeni bir depoya adet kayıt yazıp saniyedeki Kaydet
// sayısını döndürmektedir. fsyncEt=false YALNIZCA bu ölçüm içindir.
func m2Olc(t testing.TB, fsyncEt bool, adet int) float64 {
	d := depoAc(t, t.TempDir())
	defer d.Kapat()
	d.fsyncEt = fsyncEt
	metinler := make([]string, adet)
	vektorler := make([][]byte, adet)
	for i := range metinler { // hazırlık ölçüme dahil değil
		metinler[i] = testMetni(uint64(i))
		vektorler[i] = testVektoru(uint64(i))
	}
	basla := time.Now()
	for i := 0; i < adet; i++ {
		if err := d.Kaydet(uint64(i), metinler[i], vektorler[i]); err != nil {
			t.Fatal(err)
		}
	}
	return float64(adet) / time.Since(basla).Seconds()
}

// TestDiskM2KaydetHizi: M2 — saniyedeki Kaydet sayısı, fsync açık ve kapalı.
// Her mod 3 kez ölçülür, ortalama basılır. Adet M2_ADET ile değiştirilebilir:
//
//	M2_ADET=2000 go test ./dugum/ -run DiskM2 -v
func TestDiskM2KaydetHizi(t *testing.T) {
	if testing.Short() {
		t.Skip("M2 ölçümü -short ile atlanır")
	}
	adet := 500
	if s := os.Getenv("M2_ADET"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			adet = n
		}
	}
	const tekrar = 3
	var acik, kapali [tekrar]float64
	for i := 0; i < tekrar; i++ {
		acik[i] = m2Olc(t, true, adet)
		kapali[i] = m2Olc(t, false, adet)
	}
	ort := func(a [tekrar]float64) float64 { return (a[0] + a[1] + a[2]) / tekrar }
	t.Logf("M2: %d Kaydet, %d tekrar", adet, tekrar)
	t.Logf("  %-14s %12s %12s %12s %12s", "mod", "1. ölçüm", "2. ölçüm", "3. ölçüm", "ortalama")
	t.Logf("  %-14s %12.0f %12.0f %12.0f %12.0f  Kaydet/sn", "fsync açık", acik[0], acik[1], acik[2], ort(acik))
	t.Logf("  %-14s %12.0f %12.0f %12.0f %12.0f  Kaydet/sn", "fsync kapalı", kapali[0], kapali[1], kapali[2], ort(kapali))
	t.Logf("  fsync'siz sürüm %.1f kat hızlı; ancak 'OK bir sözdür' kuralını sağlamaz.", ort(kapali)/ort(acik))
}

func benchKaydet(b *testing.B, fsyncEt bool) {
	d := depoAc(b, b.TempDir())
	defer d.Kapat()
	d.fsyncEt = fsyncEt
	metin := testMetni(1)
	v := testVektoru(1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := d.Kaydet(uint64(i), metin, v); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "Kaydet/sn")
}

// go test ./dugum/ -run '^$' -bench DiskKaydet -benchtime 2000x -count 3
func BenchmarkDiskKaydetFsyncAcik(b *testing.B)   { benchKaydet(b, true) }
func BenchmarkDiskKaydetFsyncKapali(b *testing.B) { benchKaydet(b, false) }
