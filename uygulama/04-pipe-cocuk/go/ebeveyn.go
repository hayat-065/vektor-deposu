//go:build linux

// 04 — os.Pipe, exec.Command, io.ReadFull, Process.Kill, Wait (Go)
//
// Ödevdeki koordinator/embedder.go'nun sadeleştirilmiş hâlidir. Çocuk olarak C'deki ./cocuk çalışır.
//
// Kullanım: gcc -O2 -o cocuk cocuk.c
//
//	go run ./go          # io.ReadFull ile doğru okuma
//	go run ./go tekread  # YANLIŞ: tek Read — kaç bayt geldiğine bakınız
//	go run ./go oldur    # SIGKILL + Wait
//	go build -o ebeveyn-go ./go && strace -f -e trace=pipe2,clone,execve,pidfd_send_signal,waitid ./ebeveyn-go
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

func main() {
	mod := ""
	if len(os.Args) > 1 {
		mod = os.Args[1]
	}
	stdinOku, stdinYaz, _ := os.Pipe() // → pipe2
	stdoutOku, stdoutYaz, _ := os.Pipe()

	cmd := exec.Command("./cocuk")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinOku, stdoutYaz, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL} // ebeveyn ölürse çocuk da ölsün
	if err := cmd.Start(); err != nil {                                // → clone + execve
		panic(err)
	}
	stdinOku.Close() // ebeveyn kullanmadığı uçları kapatır
	stdoutYaz.Close()
	fmt.Println("[ebeveyn] çocuk pid =", cmd.Process.Pid)

	oku := bufio.NewReader(stdoutOku)
	satir, _ := oku.ReadString('\n')
	fmt.Printf("[ebeveyn] çocuktan: %q\n", satir)

	stdinYaz.Write([]byte("Değerli eşyayı kim çaldı?\n")) // → write

	v := make([]byte, 1536)
	if mod == "tekread" {
		n, _ := oku.Read(v) // YANLIŞ: tek read'in 1536 bayt getireceğinin garantisi yok
		fmt.Printf("[ebeveyn] tek Read yalnızca %d bayt getirdi!\n", n)
	} else {
		if _, err := io.ReadFull(oku, v); err != nil { // → read × n, ta ki 1536 bayt dolana kadar
			panic(err)
		}
		fmt.Println("[ebeveyn] io.ReadFull ile 1536 baytın hepsi alındı")
	}

	if mod == "oldur" {
		cmd.Process.Kill() // → pidfd_send_signal(pidfd, SIGKILL) (Go 1.23+; eskilerde kill)
	} else {
		stdinYaz.Close() // stdin EOF → çocuk kendisi çıkar
	}
	err := cmd.Wait() // → waitid(P_PIDFD) (Go 1.23+; eskilerde wait4): zombi kalmasın
	fmt.Println("[ebeveyn] çocuk bitti:", cmd.ProcessState, err)
}
