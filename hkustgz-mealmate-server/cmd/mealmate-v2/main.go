// Command mealmate-v2 runs the local Calculator experiment against an explicitly
// configured loopback OpenAI-compatible endpoint. The V1 service does not mount it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

func loopback(host string) bool { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }

// Lock a sibling, never the SQLite file itself. The kernel releases flock on
// process exit; keeping the inode also avoids unlink/reacquire races.
func lockDevDatabase(path string) (*os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	target, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) {
		dir, e := filepath.EvalSymlinks(filepath.Dir(abs))
		if e != nil {
			return nil, e
		}
		target = filepath.Join(dir, filepath.Base(abs))
	} else if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(target+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("development database lock unavailable")
	}
	return f, nil
}

func serve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mealmate-v2", flag.ContinueOnError)
	dev := fs.Bool("dev-calculator", false, "enable the local development calculator")
	listen := fs.String("listen", "127.0.0.1:8092", "numeric loopback listen address")
	provider := fs.String("provider", "", "loopback HTTP OpenAI-compatible model base URL")
	modelName := fs.String("model", "calculator-test", "local model name")
	path := fs.String("db", "", "dedicated Slice 1 SQLite file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	host, _, addrErr := net.SplitHostPort(*listen)
	u, urlErr := url.Parse(*provider)
	if !*dev || *path == "" || addrErr != nil || !loopback(host) || urlErr != nil || u.Scheme != "http" || !loopback(u.Hostname()) || u.User != nil {
		return errors.New("require -dev-calculator, -db, and numeric loopback listener/provider")
	}
	token := os.Getenv("MEALMATE_DEV_TOKEN")
	if len(token) < 16 {
		return errors.New("set MEALMATE_DEV_TOKEN to a private development token of at least 16 characters")
	}
	lock, err := lockDevDatabase(*path)
	if err != nil {
		return err
	}
	defer lock.Close()
	rt.QuietSDK()
	db, err := runs.Open(*path)
	if err != nil {
		return err
	}
	defer db.Close()
	// Restrict this developer-only provider to the explicitly configured endpoint.
	client := &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	m, err := runs.NewManager(ctx, db, rt.NewProvider(*modelName, "local-test", u.String(), client, 0), rt.WithDevelopmentCalculator(rt.Config{}))
	if err != nil {
		return err
	}
	defer m.Close()
	server := &http.Server{Addr: *listen, Handler: httpapi.DevelopmentHandler(m, token), ReadHeaderTimeout: 5 * time.Second}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := serve(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
