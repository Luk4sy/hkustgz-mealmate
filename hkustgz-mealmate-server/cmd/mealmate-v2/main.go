// Command mealmate-v2 runs the local Calculator experiment against an explicitly
// configured loopback OpenAI-compatible endpoint. The V1 service does not mount it.
package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	iofs "io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/httpapi"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func loopback(host string) bool { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }

// A new database has no inode to compare. Resolve its existing parent and do
// not treat a dangling symlink as a new database.
func resolveDatabasePath(path string, allowMissing bool) (string, os.FileInfo, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}
	target, err := filepath.EvalSymlinks(abs)
	if allowMissing && errors.Is(err, os.ErrNotExist) {
		if _, leafErr := os.Lstat(abs); leafErr == nil {
			return "", nil, fmt.Errorf("database path has a missing symlink target: %w", err)
		} else if !errors.Is(leafErr, os.ErrNotExist) {
			return "", nil, leafErr
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return "", nil, err
		}
		return filepath.Join(dir, filepath.Base(abs)), nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("database path is not a regular file: %s", target)
	}
	return target, info, nil
}

func checkDatabaseSeparation(runtimePath string, runtimeInfo os.FileInfo, catalogPath string, catalogInfo os.FileInfo) error {
	if runtimePath == catalogPath || runtimeInfo != nil && os.SameFile(runtimeInfo, catalogInfo) {
		return errors.New("Catalog and Runtime must be different files")
	}
	// A Catalog side file may not exist yet. Compare its existing base file
	// so directory aliases and case-insensitive path lookups still work.
	foldedPath := strings.ToLower(runtimePath)
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if !strings.HasSuffix(foldedPath, suffix) {
			continue
		}
		info, err := os.Stat(runtimePath[:len(runtimePath)-len(suffix)])
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check Catalog side file base: %w", err)
		}
		if info != nil && os.SameFile(info, catalogInfo) {
			return fmt.Errorf("Runtime path uses a reserved Catalog side file: %s", runtimePath)
		}
	}
	for _, suffix := range []string{".lock", "-journal", "-wal", "-shm"} {
		// Reject a dangling side-file symlink before creating its target.
		_, info, err := resolveDatabasePath(runtimePath+suffix, true)
		if err != nil {
			return fmt.Errorf("check Runtime side file: %w", err)
		}
		if info != nil && os.SameFile(info, catalogInfo) {
			return fmt.Errorf("Catalog and Runtime must be different files: Catalog aliases Runtime %s", suffix)
		}
	}
	return nil
}

// Lock a sibling, never the SQLite file itself. The kernel releases flock on
// process exit; keeping the inode also avoids unlink/reacquire races.
func lockDevDatabase(path string) (*os.File, error) {
	target, info, err := resolveDatabasePath(path, true)
	if err != nil {
		return nil, err
	}
	if info != nil {
		// A hard link can give the same Runtime a different lock and journal path.
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Nlink != 1 {
			return nil, errors.New("development Runtime database must have exactly one hard link")
		}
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

type developmentService struct {
	server              *http.Server
	manager             *runs.Manager
	cancelManagerParent context.CancelFunc
	catalogDB           *sql.DB
	catalogImages       *os.Root
	runtimeDB           *sql.DB
	lock                *os.File
	listening           bool
}

func openDevelopmentService(ctx context.Context, args []string, newProvider func(name, baseURL string) model.Model) (_ *developmentService, err error) {
	fs := flag.NewFlagSet("mealmate-v2", flag.ContinueOnError)
	dev := fs.Bool("dev-calculator", false, "enable the local development calculator")
	dining := fs.Bool("catalog-agent", false, "enable the local dining agent with a verified Catalog")
	catalogSkill := fs.Bool("catalog-agent-skill", false, "enable the embedded Catalog Agent Skill")
	realModel := fs.Bool("deepseek", false, "use the official DeepSeek API with local environment credentials")
	listen := fs.String("listen", "127.0.0.1:8092", "numeric loopback listen address")
	provider := fs.String("provider", "", "loopback HTTP OpenAI-compatible model base URL")
	modelName := fs.String("model", "calculator-test", "local model name")
	path := fs.String("db", "", "dedicated Runtime SQLite file")
	catalogPath := fs.String("catalog-db", "", "fixed published Catalog SQLite file")
	catalogDigest := fs.String("catalog-sha256", "", "expected SHA-256 of the Catalog file")
	catalogImages := fs.String("catalog-images", "", "verified Catalog image directory")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if *catalogSkill && !*dining {
		return nil, errors.New("-catalog-agent-skill requires -catalog-agent")
	}
	if *catalogImages != "" && !*dining {
		return nil, errors.New("-catalog-images requires -catalog-agent")
	}
	host, _, addrErr := net.SplitHostPort(*listen)
	base := *provider
	if *realModel {
		if !*dining || *dev || base != "" {
			return nil, errors.New("-deepseek requires -catalog-agent and the fixed official endpoint")
		}
		*modelName = strings.TrimSpace(os.Getenv("MEALMATE_MODEL"))
		if *modelName == "" || strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")) == "" {
			return nil, errors.New("DeepSeek mode requires DEEPSEEK_API_KEY and MEALMATE_MODEL")
		}
		base = rt.DeepSeekBaseURL
	}
	u, urlErr := url.Parse(base)
	if *dev == *dining || *path == "" || addrErr != nil || !loopback(host) || urlErr != nil || u.User != nil ||
		(!*realModel && (u.Scheme != "http" || !loopback(u.Hostname()))) {
		return nil, errors.New("require one of -dev-calculator or -catalog-agent, -db, and numeric loopback listener/provider")
	}
	if fs.NArg() != 0 {
		return nil, errors.New("unexpected positional arguments")
	}
	if _, err := net.ResolveTCPAddr("tcp", *listen); err != nil {
		return nil, fmt.Errorf("invalid listener address: %w", err)
	}
	token := os.Getenv("MEALMATE_DEV_TOKEN")
	if len(token) < 16 {
		return nil, errors.New("set MEALMATE_DEV_TOKEN to a private development token of at least 16 characters")
	}

	var catalogSet, digestSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "catalog-db":
			catalogSet = true
		case "catalog-sha256":
			digestSet = true
		}
	})
	if catalogSet != digestSet || (*dining && !catalogSet) {
		return nil, errors.New("supply both -catalog-db and -catalog-sha256")
	}
	if catalogSet {
		if *catalogPath == "" {
			return nil, errors.New("catalog path must not be empty")
		}
		// Only the CLI format is checked here. OpenReadOnly authenticates
		// the bytes and checks the Schema on the actual SQLite snapshot.
		if digest, err := hex.DecodeString(*catalogDigest); err != nil || len(digest) != 32 {
			return nil, errors.New("invalid catalog SHA-256: expected 64 hexadecimal digits")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runtimePath, runtimeInfo, err := resolveDatabasePath(*path, true)
	if err != nil {
		return nil, fmt.Errorf("resolve Runtime file: %w", err)
	}

	s := &developmentService{}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	if catalogSet {
		path, info, err := resolveDatabasePath(*catalogPath, false)
		if err != nil {
			return nil, fmt.Errorf("resolve catalog file: %w", err)
		}
		if err := checkDatabaseSeparation(runtimePath, runtimeInfo, path, info); err != nil {
			return nil, err
		}
		s.catalogDB, err = catalog.OpenReadOnly(ctx, path, *catalogDigest)
		if err != nil {
			return nil, err
		}
	}
	if *catalogImages != "" {
		s.catalogImages, err = os.OpenRoot(*catalogImages)
		if err != nil {
			return nil, fmt.Errorf("open Catalog image directory: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.lock, err = lockDevDatabase(runtimePath)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.runtimeDB, err = runs.Open(runtimePath)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt.QuietSDK()
	p := newProvider(*modelName, u.String())
	// Startup cancellation can stop Manager initialization. During serving,
	// Manager.Close owns cancellation after HTTP has drained.
	managerParent, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.cancelManagerParent = cancel
	stopForwarding := context.AfterFunc(ctx, cancel)
	defer stopForwarding()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var config rt.Config
	if *dining {
		config = runs.WithCatalog(config, s.catalogDB, strings.ToLower(*catalogDigest))
		if *catalogSkill {
			config, err = runs.WithCatalogAgentSkill(config)
			if err != nil {
				return nil, err
			}
		}
	} else {
		config = rt.WithDevelopmentCalculator(config)
	}
	s.manager, err = runs.NewManager(managerParent, s.runtimeDB, p, config)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	handler := httpapi.DevelopmentHandler(s.manager, token)
	if *dining {
		handler = httpapi.CatalogHandler(s.manager, token)
		var images iofs.FS
		if s.catalogImages != nil {
			images = s.catalogImages.FS()
		}
		handler = httpapi.WithCatalogDiscovery(handler, s.catalogDB, strings.ToLower(*catalogDigest), images)
	}
	s.server = &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	return s, nil
}

func (s *developmentService) close() (err error) {
	// Failed startup unwinds in reverse acquisition order. Once the listener
	// is bound, shutdown keeps the Runtime lock until both pools close.
	if s.catalogDB != nil && !s.listening {
		defer func() { err = errors.Join(err, s.catalogDB.Close()) }()
	}
	if s.catalogImages != nil {
		defer func() { err = errors.Join(err, s.catalogImages.Close()) }()
	}
	if s.manager != nil {
		s.manager.Close()
	}
	if s.cancelManagerParent != nil {
		s.cancelManagerParent()
	}
	if s.catalogDB != nil && s.listening {
		err = s.catalogDB.Close()
	}
	if s.runtimeDB != nil {
		err = errors.Join(err, s.runtimeDB.Close())
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return err
}

func (s *developmentService) run(ctx context.Context) (err error) {
	defer func() { err = errors.Join(err, s.close()) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.server.Addr)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, listener.Close())
	}
	s.listening = true
	requests, stopRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRequests()
	s.server.BaseContext = func(net.Listener) context.Context { return requests }
	// Stop open SSE subscriptions as part of HTTP shutdown, independently
	// of the workers they subscribe to.
	s.server.RegisterOnShutdown(stopRequests)
	stopped := make(chan error, 1)
	go func() {
		defer close(stopped)
		stopped <- s.server.Serve(listener)
	}()
	var serveErr error
	select {
	case serveErr = <-stopped:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdownErr := s.server.Shutdown(shutdown)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, s.server.Close())
	}
	if stoppedErr := <-stopped; serveErr == nil {
		serveErr = stoppedErr
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr)
}

func serve(ctx context.Context, args []string) error {
	// Redirects could leave the approved endpoint or forward a provider credential.
	client := &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	s, err := openDevelopmentService(ctx, args, func(name, baseURL string) model.Model {
		if baseURL == rt.DeepSeekBaseURL {
			return rt.NewDeepSeekProvider(name, strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")), client)
		}
		return rt.NewProvider(name, "local-test", baseURL, client, 0)
	})
	if err != nil {
		return err
	}
	return s.run(ctx)
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := serve(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
