# Uygulama: Ödevdeki sistem çağrıları (C ve Go)

Sistem Programlama · Dağıtık Vektör Deposu ödevine hazırlık · 1 saatlik laboratuvar

Bu klasördeki her örnek, ödevde kullanılacak bir grup sistem çağrısını **küçük ve çalışır** bir
programla göstermektedir. Örneklerin C ve Go sürümleri aynı dosya biçimlerini kullanmaktadır; biri
yazdığını öteki okuyabilmektedir.

```bash
make                    # bütün örnekleri derler (gcc ve go gerekir; Linux ya da WSL2)
make temizle
```

Örnekler `strace` ile birlikte çalıştırılmak üzere hazırlanmıştır. `strace` yoksa:
`sudo apt install strace`.

---

## Sistem çağrıları başvuru kılavuzu

Bu bölümde ödevde kullanılması muhtemel sistem çağrıları özetlenmektedir. Her çağrı için C imzası,
Go karşılığı, `strace` çıktısındaki adı, ödevde nerede kullanıldığı ve dikkat edilmesi gereken
noktalar verilmektedir. Ayrıntılar için `man 2 <çağrı>` sayfalarına bakılmalıdır.

Go'da çağrıların çoğu `os` paketi üzerinden dolaylı olarak yapılmaktadır. Doğrudan çağrı için
standart `syscall` paketi ya da daha geniş olan `golang.org/x/sys/unix` paketi kullanılmaktadır.
Go kodunun hangi çağrıyı yaptığı **tahmin edilmemeli, `strace` ile görülmelidir**: aşağıda
gösterildiği gibi `Process.Kill` bugün `kill` değil `pidfd_send_signal` çağırmaktadır.

**Özet tablo**

| Çağrı | Grup | Ödevde | Örnek |
|---|---|---|---|
| `openat`, `close`, `fstat` | Dosya | Bütün dosyalar | 01, 02 |
| `flock` | Dosya | Aynı veri klasörünün iki düğümce açılmasını önleme (isteğe bağlı) | — |
| `write`, `writev`, `pwrite` | Yazma | `metin.dat`, `vektor.dat`, `katalog.log` | 01 |
| `fsync`, `fdatasync` | Kalıcılık | Her `Kaydet` ve her `OK` öncesi | 01, 06 |
| `rename` | Kalıcılık | Dosyanın atomik olarak değiştirilmesi (isteğe bağlı) | — |
| `read`, `pread` | Okuma | Kurtarma, `Getir` | 02 |
| `ftruncate`, `fallocate` | Boyut | Kurtarma, önceden yer ayırma | 02 |
| `mmap`, `munmap`, `mremap`, `madvise`, `msync` | Bellek eşleme | `Ara`, M1 | 03 |
| `fadvise64`, `getrusage`, `clock_gettime` | Ölçüm | M1, M2, M3, M5 | 03, 05 |
| `pipe2`, `clone`, `execve`, `dup2`, `kill`/`pidfd_send_signal`, `wait4`/`waitid`, `prctl` | Process | Embedder (hazır) | 04 |
| `sendfile`, `splice` | Sıfır kopya | Yeniden kopyalama bonusu | 05 |
| `socket`, `connect`, `accept4`, `epoll_pwait` | Ağ | gRPC ve istemci sunucusu (hazır) | — |
| `futex` | Eşzamanlılık | `sync.Mutex`, `sync.RWMutex` | — |

### A. Dosya açma ve dosya bilgisi

#### `openat`

```c
int openat(int dirfd, const char *yol, int bayraklar, mode_t izin);   // open() de openat'e dönüşmektedir
```

**Go:** `os.OpenFile(yol, bayraklar, izin)`, `os.Open`, `os.Create` · **strace:** `openat`

Bir dosya açılmakta ve bir dosya tanımlayıcısı (file descriptor) döndürülmektedir. Ödevde kullanılan
bayraklar şunlardır: `O_RDONLY`, `O_WRONLY`, `O_RDWR` (erişim türü); `O_CREAT` (yoksa oluşturulur);
`O_APPEND` (her yazma dosyanın o anki sonuna yapılır); `O_TRUNC` (dosya sıfırlanır);
`O_CLOEXEC` (`execve` sonrasında çocuk process'e aktarılmaz). Go, `O_CLOEXEC` bayrağını her zaman
kendiliğinden eklemektedir.

- **Ödevde:** `metin.dat`, `vektor.dat` ve `katalog.log` `O_APPEND|O_CREAT` ile açılmaktadır.
- **Dikkat:** `O_TRUNC` ile açılan bir veri dosyası açılışta silinmiş olur; kurtarma yapılacak
  dosyalarda kullanılmamalıdır. Dosya ilk kez oluşturulduğunda, dosyanın **klasördeki kaydı**
  da kalıcı olmalıdır (bkz. `fsync`, "klasörün fsync edilmesi").

#### `close`

```c
int close(int fd);
```

**Go:** `f.Close()` · **strace:** `close`

Dosya tanımlayıcısı serbest bırakılmaktadır. Süreç `kill -9` ile öldüğünde çekirdek bütün
tanımlayıcıları kendisi kapatmaktadır.

- **Dikkat:** `close` verinin diske yazıldığını **garanti etmemektedir**; bunun için `fsync`
  gerekmektedir. `close`'un hata dönüşü de kontrol edilmelidir.

#### `fstat`

```c
int fstat(int fd, struct stat *st);
```

**Go:** `f.Stat()` → `fi.Size()` · **strace:** `fstat`, `newfstatat` ya da `statx`

Dosyanın boyutu (`st_size`), türü ve izinleri öğrenilmektedir.

- **Ödevde:** Açılışta `vektor.dat` boyutunun 1544'ün katı olup olmadığı bu çağrıyla
  denetlenmektedir (5.3); `mmap` uzunluğu da bu boyuttan hesaplanmaktadır.

#### `flock`

```c
int flock(int fd, int islem);   // LOCK_EX | LOCK_NB
```

**Go:** `syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)` · **strace:** `flock`

Dosya üzerinde **tavsiye niteliğinde** (advisory) bir kilit alınmaktadır. `LOCK_NB` verildiğinde
kilit başkasındaysa beklenmeden `EWOULDBLOCK` dönülmektedir. Kilit, süreç öldüğünde çekirdek
tarafından kendiliğinden bırakılmaktadır.

- **Ödevde (isteğe bağlı):** Aynı veri klasörünü yanlışlıkla iki düğümün birden açması bu
  kilitle önlenebilmektedir.

### B. Yazma

#### `write`

```c
ssize_t write(int fd, const void *tampon, size_t n);
```

**Go:** `f.Write(b)` · **strace:** `write`

Tampondaki `n` bayt dosyaya yazılmakta, yazılan bayt sayısı dönülmektedir. Dosya `O_APPEND` ile
açıldıysa konumlandırma ve yazma tek bir atomik adımda dosyanın sonuna yapılmaktadır.

- **Ödevde:** Her `Kaydet` isteğinde önce `metin.dat`'a, sonra `vektor.dat`'a birer `write`
  yapılmaktadır (5.2).
- **Dikkat:** `write`'ın başarıyla dönmesi verinin **çekirdeğin sayfa önbelleğine** (page cache)
  kopyalandığını gösterir, diske yazıldığını değil. Elektrik kesilirse veri kaybolabilir; bu yüzden
  ardından `fsync` yapılmaktadır. `write` istenenden az bayt yazabilmektedir (disk dolu, sinyal,
  pipe ve soketlerde sık); C'de dönüş değeri döngüyle denetlenmelidir. Go'nun `f.Write` metodu
  bütün baytlar yazılana ya da hata alınana kadar kendisi döngü kurmaktadır.

#### `writev`

```c
ssize_t writev(int fd, const struct iovec *parcalar, int adet);
```

**Go:** `unix.Writev(fd, [][]byte{baslik, metin})` (`golang.org/x/sys/unix`); soketlerde
`net.Buffers` · **strace:** `writev`

Bellekte ayrı yerlerde duran parçalar (ör. kayıt başlığı ve metin) **tek bir çağrıyla** ve sırasıyla
yazılmaktadır. Parçaları önce tek bir tampona kopyalamaya gerek kalmamaktadır. `writev` ile yazılan
veri, başka süreçlerin yazdıklarıyla araya karışmadan tek blok olarak yazılmaktadır.

- **Ödevde:** `metin.dat` kaydının başlığı (`id`, uzunluk, CRC) ile metni tek çağrıyla
  yazılabilmektedir (ölçüm: örnek 01).

#### `pwrite`

```c
ssize_t pwrite(int fd, const void *tampon, size_t n, off_t ofset);
```

**Go:** `f.WriteAt(b, ofset)` · **strace:** `pwrite64`

Verilen ofsete yazılmakta, dosyanın okuma/yazma konumu değiştirilmemektedir.

- **Dikkat:** Linux'ta dosya `O_APPEND` ile açılmışsa `pwrite` ofseti **yok sayıp sona
  eklemektedir**. Go'da `O_APPEND` ile açılmış dosyada `WriteAt` hata vermektedir. Ödevdeki
  sona ekleme düzeninde `pwrite`'a gerek yoktur.

### C. Kalıcılık

#### `fsync`

```c
int fsync(int fd);
```

**Go:** `f.Sync()` · **strace:** `fsync`

Dosyanın sayfa önbelleğindeki bütün değişmiş verisi ve üst verisi (boyut, zaman damgaları) diske
yazılmakta, disk "yazıldı" diyene kadar beklenmektedir. Ödevin **kalıcılık sözü bu çağrıya
dayanmaktadır**: `Kaydet` `nil` döndüyse kayıt, süreç hemen ardından öldürülse ya da elektrik
kesilse bile kaybolmamalıdır.

- **Ödevde:** `metin.dat` → `fsync` → `vektor.dat` → `fsync` → onay (5.2); `katalog.log` → `fsync`
  → `OK` (6.2). M2'de `fsync`'li ve `fsync`'siz yazma hızı ölçülmektedir.
- **Dikkat 1 — klasörün `fsync` edilmesi:** Yeni oluşturulan bir dosyanın `fsync` edilmesi,
  dosyanın **klasördeki adının** kalıcı olduğunu garanti etmemektedir. Dosya ilk kez
  oluşturulduğunda klasör de açılıp `fsync` edilmelidir:
  `d, _ := os.Open(klasor); d.Sync(); d.Close()`.
- **Dikkat 2 — `fsync` hatası:** `fsync` `EIO` gibi bir hata döndürdüyse çekirdek ilgili sayfaları
  "temiz" işaretlemiş olabilmektedir; aynı çağrıyı tekrarlamak yanlış bir başarı verebilmektedir.
  Güvenli davranış, onay vermemek ve düğümü durdurmaktır.
- **Dikkat 3:** `fsync` yavaştır (diske ve dosya sistemine göre milisaniyeler). Grup commit
  bonusunda birden çok kayıt tek `fsync` altında toplanmaktadır; ancak hiçbir isteğe `fsync`'ten
  **önce** onay verilmemelidir.

#### `fdatasync`

```c
int fdatasync(int fd);
```

**Go:** `syscall.Fdatasync(fd)` · **strace:** `fdatasync`

`fsync` gibidir; ancak verinin sonradan okunması için gerekmeyen üst veriler (ör. değiştirilme
zamanı) yazılmamaktadır.

- **Dikkat:** Sona ekleme yapıldığında dosya boyu değişmektedir; boyut, verinin okunabilmesi için
  gerekli olduğundan yine diske yazılmaktadır. Bu yüzden sona eklemede `fdatasync`, `fsync`'ten
  belirgin biçimde hızlı olmayabilmektedir (ölçüm: örnek 01). Kazanç ancak dosyaya önceden yer
  ayrılmışsa (`fallocate`) beklenebilmektedir.

#### `rename`

```c
int rename(const char *eski, const char *yeni);   // strace'te renameat2 de görülebilir
```

**Go:** `os.Rename(eski, yeni)` · **strace:** `rename`, `renameat` ya da `renameat2`

Aynı dosya sistemi içinde dosyanın adı **atomik olarak** değiştirilmektedir; hedef varsa yerine
geçilmektedir. Okuyanlar ya eski dosyayı ya yeni dosyayı görmektedir, yarım dosyayı görmemektedir.

- **Ödevde (isteğe bağlı):** `katalog.log` sıkıştırılmak ya da shard haritası ayrı bir dosyaya
  yazılmak istenirse güvenli sıra şudur: geçici dosyaya yaz → geçici dosyayı `fsync` et →
  `rename` → klasörü `fsync` et.

### D. Okuma

#### `read`

```c
ssize_t read(int fd, void *tampon, size_t n);
```

**Go:** `f.Read(b)`, `io.ReadFull(r, b)`, `bufio.Reader` · **strace:** `read`

Dosyanın o anki konumundan en fazla `n` bayt okunmakta ve konum ilerletilmektedir. Dosya sonunda
`0` dönülmektedir.

- **Ödevde:** Açılışta `metin.dat` baştan okunmaktadır (5.3). Embedder'dan vektör de pipe'tan
  `read` ile alınmaktadır (hazır kod).
- **Dikkat:** `read` istenenden **az** bayt dönebilmektedir; bu hata değildir. Özellikle pipe ve
  soketlerde sık görülmektedir: pipe'tan 1536 bayt tek `read` ile gelmeyebilmektedir (örnek 04).
  Tam sayıda bayt gerektiğinde döngü kurulmalı ya da Go'da `io.ReadFull` kullanılmalıdır.

#### `pread`

```c
ssize_t pread(int fd, void *tampon, size_t n, off_t ofset);
```

**Go:** `f.ReadAt(b, ofset)` · **strace:** `pread64`

Verilen ofsetten okunmakta, dosyanın konumu **değiştirilmemektedir**. Bu yüzden aynı dosya
tanımlayıcısı üzerinde birden çok goroutine kilitsiz ve güvenle `pread` yapabilmektedir.

- **Ödevde:** `Getir` için `id → ofset` haritasından bulunan konumdaki metin doğrudan
  okunmaktadır (5.4).
- **Dikkat:** Go'da `ReadAt` istenen kadar bayt okuyamazsa hata (`io.EOF`) dönmektedir; yarım kayıt
  bu şekilde de fark edilebilmektedir.

### E. Dosya boyutunun değiştirilmesi

#### `ftruncate`

```c
int ftruncate(int fd, off_t uzunluk);
```

**Go:** `f.Truncate(uzunluk)` · **strace:** `ftruncate`

Dosyanın boyu verilen uzunluğa getirilmektedir. Dosya kısaltılırsa sondaki veri silinmekte,
uzatılırsa aradaki alan sıfırlarla doldurulmaktadır.

- **Ödevde:** Açılışta bulunan yarım ya da CRC'si bozuk son kayıt kesilmektedir (5.3; örnek 02).
- **Dikkat:** Kesme işleminden sonra da `fsync` yapılmalıdır; yoksa kesme işlemi de çökmeyle
  kaybolabilmektedir. Kesme noktası **son geçerli kaydın sonu** olmalıdır; dosyanın ortasındaki bir
  bozulmada ne yapılacağı ayrıca düşünülmelidir (örnek 02, egzersiz 2).

#### `fallocate`

```c
int fallocate(int fd, int kip, off_t ofset, off_t uzunluk);
```

**Go:** `syscall.Fallocate(fd, kip, ofset, uzunluk)` · **strace:** `fallocate`

Dosyaya disk üzerinde önceden yer ayrılmaktadır. `kip = 0` ile dosya boyu da büyütülmekte (yeni alan
sıfırlarla görünür), `FALLOC_FL_KEEP_SIZE` ile boyut değiştirilmeden yalnızca yer ayrılmaktadır.

- **Ödevde (ölçüm ya da bonus için):** Yer önceden ayrılırsa sonraki yazmalar dosya boyunu
  değiştirmez ve `fdatasync` hızlanabilir.
- **Dikkat:** `kip = 0` kullanıldığında dosyanın sonu sıfırlarla dolu olmaktadır; açılışta
  "gerçek son" CRC ile ayrıca bulunmalıdır. Her dosya sistemi desteklememektedir
  (`EOPNOTSUPP`).

### F. Bellek eşleme

#### `mmap`

```c
void *mmap(void *adres, size_t uzunluk, int koruma, int bayraklar, int fd, off_t ofset);
```

**Go:** `syscall.Mmap(fd, ofset, uzunluk, syscall.PROT_READ, syscall.MAP_SHARED)` → `[]byte` ·
**strace:** `mmap`

Dosyanın bir bölümü sürecin adres uzayına eşlenmektedir. Eşlenen bölge bir dizi gibi okunmakta,
`read` çağrısı ve kullanıcı belleğine kopya gerekmemektedir: sayfalar ilk dokunuşta **page fault**
ile çekirdeğin sayfa önbelleğinden getirilmektedir. Sayfa önbellekteyse *minor*, diskten okunması
gerekiyorsa *major* page fault oluşmaktadır.

- `koruma`: `PROT_READ` (ödevde yalnızca okuma yeterlidir), `PROT_WRITE`.
- `bayraklar`: `MAP_SHARED` (dosyadaki değişiklikler eşlemede görünür), `MAP_PRIVATE`
  (yazma-üzerine-kopya).
- `ofset` sayfa boyutunun (genellikle 4096; Go'da `os.Getpagesize()`) katı olmalıdır.
- Eşleme yapıldıktan sonra dosya kapatılabilmektedir; eşleme geçerli kalmaktadır.
- **Ödevde:** `Ara`, `mmap` edilmiş `vektor.dat` üzerinde brute-force iç çarpım yapmaktadır (5.4);
  M1'de `read` ile karşılaştırılmaktadır (örnek 03).
- **Dikkat 1 — boş dosya:** `uzunluk = 0` ile `mmap` **`EINVAL`** hatası vermektedir. Yeni açılmış
  bir düğümde `vektor.dat` boştur; bu durum ayrıca ele alınmalıdır.
- **Dikkat 2 — büyüme:** Eşleme sabit uzunluktadır; dosya `write` ile büyüdüğünde yeni kayıtlar
  eşlemenin **dışında** kalmaktadır. Eşleme yenilenmeli (`munmap` + `mmap` ya da `mremap`) ya da
  baştan dosyadan büyük ayrılmalıdır. Hangi yöntem seçilirse README'de açıklanmalıdır.
- **Dikkat 3 — SIGBUS:** Eşlemenin dosya sonundan sonraki sayfalarına dokunulursa süreç **`SIGBUS`**
  ile çökmektedir. Eşleme dosyadan büyük ayrıldıysa yalnızca dosyada gerçekten bulunan kayıtlar
  okunmalıdır.
- **Dikkat 4 — eşzamanlılık:** `MAP_SHARED` eşlemede, aynı dosyaya `write` ile eklenen veri
  eşlemenin kapsadığı bölgede kopyasız olarak görünmektedir. Eşleme yenilenirken arama yapan
  goroutine'lerin eski eşlemeyi kullanmadığı kilitle (`sync.RWMutex`) güvenceye alınmalıdır.

#### `munmap`

```c
int munmap(void *adres, size_t uzunluk);
```

**Go:** `syscall.Munmap(b)` · **strace:** `munmap`

Eşleme kaldırılmaktadır.

- **Dikkat:** `munmap`'ten sonra eski `[]byte` dilimine dokunulursa süreç **`SIGSEGV`** ile
  çökmektedir; Go bu belleği korumamaktadır. Hiçbir goroutine'in eski dilimi kullanmadığından emin
  olunmadan `munmap` yapılmamalıdır.

#### `mremap`

```c
void *mremap(void *eski, size_t eski_uzunluk, size_t yeni_uzunluk, int bayraklar, ...);
```

**Go:** `unix.Mremap(b, yeniUzunluk, unix.MREMAP_MAYMOVE)` (`golang.org/x/sys/unix`) ·
**strace:** `mremap`

Var olan eşleme (Linux'a özgü olarak) büyütülmekte ya da küçültülmektedir.
`MREMAP_MAYMOVE` ile eşleme başka bir adrese taşınabilmektedir.

- **Dikkat:** Eşleme taşınırsa eski adres geçersiz olmaktadır; `munmap` için verilen uyarı burada
  da geçerlidir.

#### `madvise`

```c
int madvise(void *adres, size_t uzunluk, int ipucu);
```

**Go:** `syscall.Madvise(b, syscall.MADV_SEQUENTIAL)` · **strace:** `madvise`

Çekirdeğe eşlemenin nasıl kullanılacağı hakkında **ipucu** verilmektedir: `MADV_SEQUENTIAL` (baştan
sona okunacak; agresif önden okuma), `MADV_RANDOM` (rastgele erişim; önden okuma yapma),
`MADV_WILLNEED` (yakında gerekecek; şimdiden yükle).

- **Ödevde:** M1 ölçümünde ipucu verilerek ve verilmeden süre karşılaştırılabilmektedir.
- **Dikkat:** İpucunun etkisi makineye ve dosya sistemine göre değişmektedir; hızlandırdığı ölçmeden
  varsayılmamalıdır. Go çalışma zamanı da kendi belleği için `madvise` çağırmaktadır; `strace`
  çıktısında bunlar ayrıca görülmektedir.

#### `msync`

```c
int msync(void *adres, size_t uzunluk, int bayraklar);   // MS_SYNC
```

**Go:** `unix.Msync(b, unix.MS_SYNC)` · **strace:** `msync`

`PROT_WRITE` ile eşlenip **eşleme üzerinden** değiştirilen sayfalar diske yazılmaktadır (`mmap`
için `fsync`'in karşılığıdır).

- **Ödevde:** Eşleme yalnızca okunmakta, yazma `write` + `fsync` ile yapılmaktadır; bu düzende
  `msync` gerekmemektedir.

### G. Önbellek ve ölçüm

#### `posix_fadvise`

```c
int posix_fadvise(int fd, off_t ofset, off_t uzunluk, int ipucu);   // POSIX_FADV_DONTNEED
```

**Go:** `unix.Fadvise(fd, 0, 0, unix.FADV_DONTNEED)` · **strace:** `fadvise64`

Çekirdeğe dosya erişimi hakkında ipucu verilmektedir. `POSIX_FADV_DONTNEED` ile dosyanın sayfa
önbelleğindeki **temiz** (diske yazılmış) sayfaları atılmaktadır.

- **Ödevde:** M1'deki **soğuk önbellek** ölçümü, root yetkisi gerektiren
  `echo 3 > /proc/sys/vm/drop_caches` yerine bu çağrıyla yapılabilmektedir (örnek 03, `soguk`).
- **Dikkat:** Henüz diske yazılmamış (kirli) sayfalar atılmamaktadır; önce `fsync` yapılmalıdır.

#### `getrusage`

```c
int getrusage(int kim, struct rusage *kullanim);   // RUSAGE_SELF, RUSAGE_CHILDREN, RUSAGE_THREAD
```

**Go:** `syscall.Getrusage(syscall.RUSAGE_SELF, &ru)` · **strace:** `getrusage`

Sürecin kaynak kullanımı okunmaktadır: kullanıcı ve çekirdek CPU süresi (`ru_utime`, `ru_stime`),
minor ve major page fault sayıları (`ru_minflt`, `ru_majflt`), en yüksek bellek (`ru_maxrss`),
gönüllü ve zorunlu bağlam değişimleri (`ru_nvcsw`, `ru_nivcsw`).

- **Ödevde:** M1'de page fault sayıları bu çağrıyla ölçülmektedir. Ölçülecek işlemin **önünde ve
  arkasında** çağrılıp fark alınmalıdır.

#### `clock_gettime`

```c
int clock_gettime(clockid_t saat, struct timespec *t);   // CLOCK_MONOTONIC
```

**Go:** `time.Now()`, `time.Since()` · **strace:** genellikle **görünmez**

Süre ölçümünde `CLOCK_MONOTONIC` kullanılmalıdır (sistem saati ayarlansa da geri gitmez). Bu çağrı
Linux'ta çoğunlukla **vDSO** üzerinden çekirdeğe girmeden yapılmaktadır; bu nedenle `strace`
çıktısında görünmemektedir. M3 yorumlanırken bu durum hesaba katılmalıdır.

### H. Process ve pipe (hazır kod: `koordinator/embedder.go`)

#### `pipe2`

```c
int pipe2(int fd[2], int bayraklar);   // fd[0]: okuma ucu, fd[1]: yazma ucu; O_CLOEXEC
```

**Go:** `os.Pipe()` · **strace:** `pipe2`

Tek yönlü bir veri kanalı oluşturulmaktadır. Linux'ta pipe'ın varsayılan kapasitesi 64 KiB'tır;
`PIPE_BUF` (4096 bayt) kadar ve daha küçük yazmalar atomiktir.

- **Ödevde:** Koordinatör embedder'ın stdin'ine bir pipe'tan metin yazmakta, stdout'undan ikinci bir
  pipe'tan 1536 bayt okumaktadır (3.4).
- **Dikkat:** Okuyan taraf ancak **bütün** yazma uçları kapandığında `EOF` almaktadır; kullanılmayan
  uçlar her iki süreçte de kapatılmalıdır. Okuyucu kalmamış bir pipe'a yazan süreç `SIGPIPE`
  almakta ya da `EPIPE` hatası görmektedir.

#### `fork` / `clone`

```c
pid_t fork(void);   // glibc'de clone(..., SIGCHLD) ile yapılmaktadır
```

**Go:** `exec.Command(...).Start()` · **strace:** C'de ve Go'da `clone` (bayraklar farklıdır)

Süreç kopyalanarak bir çocuk süreç oluşturulmaktadır. C'de `fork` çocukta `0`, ebeveynde çocuğun
PID'ini dönmektedir. Go doğrudan `fork` sunmamakta; `Start` metodu çocuğu
`clone(CLONE_VM|CLONE_VFORK|CLONE_PIDFD|SIGCHLD)` ile oluşturup hemen `execve` yapmaktadır.
`CLONE_VM` ile bellek kopyalanmamakta, `CLONE_VFORK` ile ebeveyn `execve`'ye kadar beklemektedir.
Go 1.23 ve sonrası Linux'ta aynı çağrıda çocuk için bir **pidfd** (sürece bağlı dosya
tanımlayıcısı) da alınmaktadır (`CLONE_PIDFD`).

#### `execve`

```c
int execve(const char *yol, char *const argv[], char *const envp[]);
```

**Go:** `exec.Command(yol, argumanlar...)` · **strace:** `execve`

Sürecin programı tümüyle değiştirilmektedir; PID aynı kalmaktadır. Başarılı olursa geri
dönülmemektedir. `O_CLOEXEC` işaretli olmayan dosya tanımlayıcıları yeni programa aktarılmaktadır.

#### `dup2`

```c
int dup2(int eski, int yeni);   // Linux'ta dup3 de kullanılmaktadır
```

**Go:** `cmd.Stdin`, `cmd.Stdout` alanları atanınca kendiliğinden · **strace:** `dup2` ya da `dup3`

`eski` tanımlayıcı `yeni` numaraya kopyalanmaktadır. Çocukta pipe uçları `0` (stdin) ve `1`
(stdout) numaralarına bu çağrıyla yerleştirilmektedir. Kopyada `O_CLOEXEC` bayrağı
bulunmadığından bu uçlar `execve` sonrasında da açık kalmaktadır.

#### `kill` / `pidfd_send_signal`

```c
int kill(pid_t pid, int sinyal);                                  // SIGKILL, SIGTERM
int pidfd_send_signal(int pidfd, int sinyal, siginfo_t *bilgi, unsigned bayraklar);
```

**Go:** `cmd.Process.Kill()`, `cmd.Process.Signal(syscall.SIGTERM)` · **strace:** C'de `kill`,
Go 1.23+ Linux'ta `pidfd_send_signal`

Bir sürece sinyal gönderilmektedir. `SIGKILL` yakalanamamakta ve yok sayılamamaktadır; süreç
hemen sonlandırılmaktadır. `pidfd_send_signal`, sinyali PID yerine pidfd'ye göndererek, PID'in
başka bir sürece yeniden verilmiş olması riskini ortadan kaldırmaktadır.

- **Ödevde:** 5 saniyede cevap vermeyen embedder `SIGKILL` ile öldürülmektedir (3.4). Testlerde
  düğümler `docker kill -s KILL` ile, yani `SIGKILL` ile öldürülmektedir.

#### `wait4` / `waitid`

```c
pid_t wait4(pid_t pid, int *durum, int secenekler, struct rusage *kullanim);   // waitpid'in özü
int waitid(idtype_t tur, id_t id, siginfo_t *bilgi, int secenekler);         // P_PID, P_PIDFD
```

**Go:** `cmd.Wait()` · **strace:** C'de `wait4`, Go 1.23+ Linux'ta `waitid(P_PIDFD, ...)`

Çocuğun sonlanması beklenmekte ve çıkış durumu alınmaktadır (`WIFEXITED`, `WEXITSTATUS`,
`WIFSIGNALED`, `WTERMSIG`). Sonlanmış ama ebeveyni tarafından beklenmemiş çocuk **zombi** (`Z`)
olarak kalmaktadır (örnek 04, `oldur`).

#### `prctl(PR_SET_PDEATHSIG)`

```c
int prctl(PR_SET_PDEATHSIG, SIGKILL);   // çocukta çağrılır
```

**Go:** `cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}` · **strace:** `prctl`

Ebeveyn öldüğünde çocuğa gönderilecek sinyal belirlenmektedir. Koordinatör `kill -9` ile
öldürüldüğünde embedder'ın da öldürülmesi ve yetim süreç kalmaması bu yolla sağlanmaktadır.

### I. Sıfır kopya ve ağ

#### `sendfile`

```c
ssize_t sendfile(int cikis_fd, int giris_fd, off_t *ofset, size_t n);
```

**Go:** `io.Copy(tcpBaglantisi, dosya)` (kendiliğinden) ya da `syscall.Sendfile` ·
**strace:** `sendfile`

Bir dosyadaki veri, kullanıcı belleğine hiç kopyalanmadan, çekirdek içinde doğrudan sokete (ya da
başka bir dosyaya) aktarılmaktadır. `read` + `write` döngüsüne göre hem çağrı sayısı hem de
kopyalama azalmaktadır (örnek 05). Giriş tarafı normal bir dosya olmalıdır; tek çağrıda en fazla
yaklaşık 2 GB aktarılmaktadır.

- **Ödevde:** Yeniden kopyalama bonusunda dosya aktarımı ham TCP ve `sendfile` ile yapılmaktadır.
- **Dikkat:** Go'da `io.Copy(*net.TCPConn, *os.File)` `sendfile`'ı **kendiliğinden** seçmektedir;
  bonusta kullanıldığı `strace` çıktısıyla gösterilmelidir.

#### `splice`

```c
ssize_t splice(int giris, loff_t *giris_ofset, int cikis, loff_t *cikis_ofset, size_t n, unsigned bayraklar);
```

**Go:** `io.Copy` bazı durumlarda kendiliğinden · **strace:** `splice`

İki tanımlayıcı arasında kopyasız aktarım yapılmaktadır; uçlardan biri **pipe** olmalıdır.
Soketten dosyaya kopyasız aktarım (soket → pipe → dosya) bu çağrıyla yapılabilmektedir.

#### `socket`, `connect`, `accept4`, `epoll_pwait`

**Go:** `net.Dial`, `net.Listen`, gRPC · **strace:** `socket`, `connect`, `bind`, `listen`,
`accept4`, `epoll_ctl`, `epoll_pwait`

İstemci sunucusu (7000), küme üyeliği (7001) ve düğümlerin gRPC sunucuları bu çağrılarla
çalışmaktadır. Go'nun ağ katmanı soketleri bloklamayan (non-blocking) kipte açıp `epoll` ile
izlemektedir; bu kod hazır verilmektedir.

### J. Eşzamanlılık

#### `futex`

```c
long futex(uint32_t *adres, int islem, uint32_t deger, ...);   // doğrudan çağrılmaz
```

**Go:** `sync.Mutex`, `sync.RWMutex`, kanallar (dolaylı) · **strace:** `futex`

Kilit için bekleyen iş parçacıkları çekirdekte bu çağrıyla uyutulup uyandırılmaktadır.
Kilit boştayken alınması sistem çağrısı gerektirmemektedir; `futex` yalnızca **çekişme** (aynı anda
kilidi isteyen birden çok goroutine) olduğunda görünmektedir. Go çalışma zamanı kendi işleri için
de `futex` kullandığından `strace -f` çıktısında her zaman bir miktar görülmektedir.

- **Ödevde:** `Ara` ile `Kaydet`'in eşzamanlı çalışması (5.4) ve `mmap` eşlemesinin yenilenmesi
  kilitle korunmaktadır. M3'te görülen `futex` sayısı bu açıdan yorumlanabilmektedir.

---

## 0. Ödevin akışı

Bir cümlenin sisteme nasıl girdiği ve bir sorunun nasıl cevaplandığı adım adım
[ödevin akışı](../odev/ODEV-AKISI.md) dosyasında anlatılmaktadır. Laboratuvara başlamadan önce okuyunuz;
aşağıdaki örneklerin her biri o akıştaki bir adımın sistem çağrısı düzeyindeki karşılığıdır.

---

## 1 saatlik plan

| Süre | Konu | Örnek |
|---|---|---|
| 0–10 dk | [Ödevin akışı](../odev/ODEV-AKISI.md), `make` | — |
| 10–20 dk | `write`, `writev`, `fsync`, `fdatasync` | 01 |
| 20–30 dk | Çökme sonrası kurtarma: `pread`, CRC, `ftruncate` | 02 |
| 30–40 dk | `read` ile `mmap`, page fault, `madvise` | 03 |
| 40–50 dk | `pipe2`, `fork`/`clone`, `execve`, `kill`, `wait4`, zombi | 04 |
| 50–60 dk | Sıfır kopya (`sendfile`) ve mini Kafka | 05, 06 |

Yetişmeyen egzersizler evde tamamlanmalıdır.

---

## 01 — `write`, `writev`, `fsync`, `fdatasync`

Ödevde: `DiskDepo.Kaydet` (5.2), ölçüm M2, grup commit bonusu, bonus ölçüm M5 (`writev`, `fdatasync`).

```bash
cd 01-yazma-fsync
rm -f /tmp/m.dat; ./yaz /tmp/m.dat 2000 yok
rm -f /tmp/m.dat; ./yaz /tmp/m.dat 2000 fsync
rm -f /tmp/m.dat; ./yaz /tmp/m.dat 2000 fdatasync
rm -f /tmp/m.dat; ./yaz /tmp/m.dat 2000 fsync writev
./yaz-go /tmp/g.dat 2000 fsync
strace -c -e trace=write,writev,fsync,fdatasync ./yaz /tmp/x.dat 500 fsync writev
```

Bu makinede ölçülen örnek (NVMe disk): `fsync`'siz yaklaşık 1.000.000 kayıt/sn, `fsync`'li
yaklaşık 1.100 kayıt/sn. Sizin diskinizde farklı olacaktır; ölçünüz.

**Egzersizler**

1. `yok` ile `fsync` arasındaki farkı kendi bilgisayarınızda ölçünüz (3 tekrar). Fark neden bu kadar büyüktür?
2. `fsync`'siz yazılmış bir kaydın, program `OK` dedikten sonra hangi durumda kaybolabileceğini açıklayınız. `kill -9` yeterli midir, yoksa elektrik kesintisi mi gerekir?
3. `strace` çıktısında `write` yerine `writev` görünce kaç çağrı azaldı? `writev` neden `memcpy` ile tek tampona kopyalamaktan daha iyidir?
4. `fdatasync`, sona ekleme yaparken `fsync`'ten neden pek hızlı değildir? (İpucu: dosya boyu değişmektedir.)

## 02 — Çökme sonrası kurtarma: `pread`, CRC, `ftruncate`

Ödevde: `AcDiskDepo` (5.3), `Getir`, test T3.

```bash
cd 02-kurtarma
rm -f /tmp/k.dat
./kurtar yaz /tmp/k.dat 20
./kurtar yarim /tmp/k.dat         # write'ın ortasında kill -9 olmuş gibi
./kurtar ac /tmp/k.dat 7          # yarım sonu keser, 7 numaralı kaydı pread ile okur
./kurtar-go ac /tmp/k.dat 19      # Go sürümü aynı dosyayı açar
strace -e trace=pread64,ftruncate,fsync ./kurtar ac /tmp/k.dat 3
```

**Egzersizler**

1. `./kurtar yarim` çalıştırdıktan sonra `ls -l` ile dosya boyuna, `./kurtar ac`'tan sonra tekrar bakınız. Kaç bayt kesildi?
2. Dosyanın **ortasındaki** bir baytı bozunuz: `printf 'Z' | dd of=/tmp/k.dat bs=1 seek=200 conv=notrunc`. `ac` ne yaptı? Bu davranış doğru mudur? Ödevde aynı şey olsa ne yapardınız?
3. Gerçek bir çökme deneyiniz: `../01-yazma-fsync/yaz /tmp/k.dat 100000 fsync &` başlatıp birkaç saniye sonra `kill -9 %1` yapınız, ardından `./kurtar ac /tmp/k.dat`. (01'in kayıt biçimi aynıdır.)
4. Ödevde iki dosya vardır: `metin.dat` 120 kayıt, `vektor.dat` 119 kayıt bulundu. Ne yapmalısınız?

## 03 — `read` ile `mmap`, page fault, `madvise`

Ödevde: `DiskDepo.Ara` (5.4), ölçüm M1, test T5, bonus ölçüm M5 (`madvise`). Dosya biçimi `vektor.dat` ile aynıdır.

```bash
cd 03-mmap-arama
./ara uret /tmp/v.dat 200000          # ~300 MB; 1.000.000 → ~1,5 GB
./ara read /tmp/v.dat
./ara mmap /tmp/v.dat
./ara mmap /tmp/v.dat soguk           # posix_fadvise ile önbellekten atılmış dosya
./ara mmap /tmp/v.dat soguk seq       # + madvise(MADV_SEQUENTIAL)
./ara-go mmap /tmp/v.dat
strace -c ./ara read /tmp/v.dat ; strace -c ./ara mmap /tmp/v.dat
```

Çıktıda en üstte `12345` numaralı kayıt (skor ≈ 1) görünmelidir; sorgu bu kaydın biraz
bozulmuş hâlidir.

**Egzersizler**

1. `read` ve `mmap` için süreyi ve **minor fault** sayısını karşılaştırınız. `read` sürümünde minor fault neden çok yüksektir? (İpucu: `malloc` ile alınan 300 MB.)
2. `soguk` ile **major fault** sayısı neden arttı? Major fault sırasında çekirdek ne yapmaktadır?
3. `seq` ipucu sizin makinenizde hızlandırdı mı, yavaşlattı mı? Ölçmeden yorum yapmayınız.
4. Ödevde `vektor.dat` büyürken arama devam etmektedir. `mmap` edilmiş bölgenin sonuna yeni kayıt eklenince ne yapılmalıdır?

## 04 — `pipe2`, `fork`/`clone`, `execve`, `read` döngüsü, `kill`, `wait4`

Ödevde: hazır verilen `koordinator/embedder.go` (savunmada sorulabilir).

```bash
cd 04-pipe-cocuk
./ebeveyn
./ebeveyn oldur                        # zombi (Z) durumunu görünüz
./ebeveyn-go tekread                   # YANLIŞ okuma: kaç bayt geldi?
./ebeveyn-go
strace -f -e trace=pipe2,clone,execve,kill,wait4 ./ebeveyn
go build -o ebeveyn-go ./go && strace -f -e trace=pipe2,clone,execve,pidfd_send_signal,waitid ./ebeveyn-go oldur
```

**Egzersizler**

1. 1536 bayt kaç `read` çağrısıyla geldi? Çocuğu değiştirip tek `write` ile yazdırınız; şimdi kaç `read` gerekiyor? Bu her zaman böyle midir?
2. `ebeveyn oldur` çıktısındaki `Z` ne demektir? `waitpid` hiç çağrılmasaydı ne olurdu?
3. `strace` çıktısında `fork()` yerine hangi çağrıyı görüyorsunuz? Go sürümünde çocuk nasıl oluşturuluyor, `Kill` ve `Wait` hangi çağrılara dönüşüyor? `pidfd` neden kullanılıyor?
4. Ebeveyn `kill -9` ile öldürülürse çocuğa ne olur? Go sürümündeki `Pdeathsig` satırını silip deneyiniz.

## 05 — Sıfır kopya: `read`+`write` ile `sendfile`

Ödevde: yeniden kopyalama bonusu (düğümden düğüme dosya aktarımı), bonus ölçüm M5 (`sendfile`).
Kafka da tüketiciye veriyi bu yolla göndermektedir (bkz. sondaki "Genel kültür" bölümü).

```bash
cd 05-sifir-kopya
./kopya uret /tmp/buyuk.bin 512
./kopya readwrite /tmp/buyuk.bin
./kopya sendfile  /tmp/buyuk.bin
./kopya-go readwrite /tmp/buyuk.bin
./kopya-go iocopy    /tmp/buyuk.bin
strace -f -c -e trace=read,write,sendfile ./kopya-go iocopy /tmp/buyuk.bin
```

Bu makinede ölçülen örnek (512 MB, yerel TCP): `readwrite` 16.384 çağrı ve 0,15 sn çekirdek
CPU; `sendfile` 1 çağrı ve 0,04 sn çekirdek CPU.

**Egzersizler**

1. İki modda **çekirdek CPU süresini** karşılaştırınız. Duvar saati süresi neden bu kadar farklı değildir? (İpucu: alıcı taraf da veriyi kopyalamaktadır.)
2. `readwrite` modunda veri kaç kez kopyalanmaktadır? `sendfile`'da kaç kez? Bir şekil çiziniz.
3. Go'daki `iocopy` modu, kodda hiç `sendfile` yazmadığı hâlde `strace`'te `sendfile` göstermektedir. Neden? Ödevin bonusunda bunu nasıl **kanıtlarsınız**?
4. `sendfile` neden yalnızca dosyadan sokete (ya da dosyaya) çalışır da sokettan dosyaya çalışmaz? Hangi çağrı (`splice`) bu işi yapabilir?

## 06 — Mini Kafka: append-only log, indeks, toplu `fsync`, kurtarma

```bash
cd 06-mini-kafka
./kafka-go uret /tmp/p0 500            # her mesajda fsync (Kafka'da acks=all + flush her mesaj)
./kafka-go uret /tmp/p0 5000 100       # her 100 mesajda bir fsync: "grup commit"
./kafka-go tuket /tmp/p0 3 5           # ofset 3'ten 5 mesaj: indeks mmap, mesaj pread
./kafka-go yarim /tmp/p0
./kafka-go kurtar /tmp/p0
```

**Egzersizler**

1. `toplu` değerini 1, 10, 100, 1000 yapıp mesaj/sn ölçünüz ve tablo yapınız.
2. `toplu=100` iken program 50. mesajda `kill -9` ile ölürse, istemciye "yazıldı" denmiş kaç mesaj kaybolabilir? Ödevdeki grup commit bonusunda bu sorun nasıl önlenmelidir? (İpucu: `OK`, `fsync`'ten **sonra** dönülmelidir.)
3. İndeks dosyası neden `fsync` edilmiyor da yine de güvenli? Kafka da aynısını yapmaktadır.
4. Segment boyutu 1 MB'ı geçince yeni bir `.log` dosyası açılmasını ekleyiniz (Kafka'da "log segment roll").

---

## Genel kültür: Kafka benzerliği

Bu bölüm ödevin bir parçası değildir; ödevdeki tasarımın endüstride nerede karşılık bulduğunu
göstermek için eklenmiştir.

| Kafka | Bu ödev |
|---|---|
| Partition | Shard |
| Replication factor | `R` |
| Append-only log segmentleri | `metin.dat`, `vektor.dat`, `katalog.log` |
| Açılışta CRC ile log kurtarma | Düğümün açılışta CRC + `ftruncate` yapması |
| `mmap` edilen ofset indeksi | `mmap` edilen `vektor.dat` |
| `acks=all` | `R` onay gelince `OK` |
| Controller | Koordinatör ve shard haritası |
| Tüketiciye `sendfile` ile sıfır kopya | Bonus: yeniden kopyalamada `sendfile` |

Fark: Kafka her mesajda `fsync` yapmamakta; işletim sisteminin sayfa önbelleğine ve kopyalara
güvenmektedir. Ödevde ise her kayıtta `fsync` zorunludur. Bunun bedeli örnek 01 ve 06'da ölçülmektedir.
