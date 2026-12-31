// Velafall Agent reports host metrics. Plugin lifecycle operations require the local helper.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

const version = "1.6.3"

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "agent-release":
			fmt.Println(agentRelease)
			return
		case "self-update":
			scheduledUpdate()
			return
		}
	}
	if runHelper() {
		return
	}
	if len(os.Args) < 2 || (os.Args[1] != "enroll" && os.Args[1] != "run") {
		log.Fatal("Укажите команду enroll или run")
	}
	flags := flag.NewFlagSet("velafall-agent", flag.ExitOnError)
	dir := flags.String("state-dir", defaultStateDir, "каталог регистрации")
	panel := flags.String("panel", "", "HTTPS-адрес панели")
	flags.Parse(os.Args[2:])
	if defaultStateDir == "" && !filepath.IsAbs(*dir) {
		log.Fatal("Укажите полный путь --state-dir")
	}
	if flags.NArg() != 0 {
		log.Fatal("Лишние аргументы")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	c := client(nil)
	if os.Args[1] == "enroll" {
		input := bufio.NewScanner(io.LimitReader(os.Stdin, 4097))
		if !input.Scan() || len(input.Bytes()) > 4096 {
			log.Fatal("Введите токен приглашения через stdin")
		}
		if err := enroll(ctx, c, *dir, strings.TrimSuffix(*panel, "/"), readToken(input.Text())); err != nil {
			log.Fatal(err)
		}
		return
	}
	s, err := load(*dir)
	if err != nil {
		log.Fatal(err)
	}
	if s.ID == 0 {
		log.Fatal("Завершите регистрацию агента")
	}
	a := agent{client: c, state: s, dir: *dir}
	if err = a.run(ctx); err != nil {
		log.Fatal(err)
	}
}

// Windows PowerShell may prefix redirected input with the UTF-8 byte order mark.
func readToken(line string) string {
	return strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
}
