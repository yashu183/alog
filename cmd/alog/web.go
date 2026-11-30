package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"alog/internal/engine"
	"alog/internal/web"
)

func cmdWeb(args []string) error {
	fs := flag.NewFlagSet("web", flag.ExitOnError)
	port := fs.Int("port", 7070, "port on 127.0.0.1 (0 = any free port)")
	open := fs.Bool("open", false, "open the page in your browser")
	dir := fs.String("dir", ".", "project directory")
	_ = fs.Parse(args)

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	srv := &web.Server{Eng: eng}
	ln, err := srv.Listen(*port)
	if err != nil {
		return fmt.Errorf("%w (try --port 0 for any free port)", err)
	}
	url := "http://" + ln.Addr().String() + "/"
	fmt.Fprintf(os.Stderr, "alog web: %s  (read-only, this machine only; Ctrl-C to stop)\n", url)
	if *open {
		openBrowser(url)
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return hs.Serve(ln)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
