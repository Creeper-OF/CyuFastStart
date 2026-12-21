package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"cyufaststart/internal/api"
	"cyufaststart/internal/engine"
	"cyufaststart/internal/store"
	"cyufaststart/internal/web"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Printf("CyuFastStart %s\n", api.AppVersion)
		return
	}

	defaultData := os.Getenv("CYUFASTSTART_DATA_DIR")
	if defaultData == "" {
		if pkgVar := os.Getenv("TRIM_PKGVAR"); pkgVar != "" {
			defaultData = filepath.Join(pkgVar, "data")
		} else {
			defaultData = "/var/lib/cyufaststart"
		}
	}

	socketPath := flag.String("socket", os.Getenv("CYUFASTSTART_SOCKET"), "Unix socket path for fnOS desktop gateway")
	listenAddr := flag.String("listen", os.Getenv("CYUFASTSTART_LISTEN"), "optional TCP listen address (empty = pure fnOS desktop socket)")
	dataDir := flag.String("data", defaultData, "persistent data directory")
	flag.Parse()

	if *socketPath == "" && *listenAddr == "" {
		*listenAddr = "127.0.0.1:18530"
	}

	st, err := store.Open(*dataDir)
	if err != nil {
		log.Fatalf("open store (%s): %v", *dataDir, err)
	}
	mgr := engine.NewManager(st)
	mgr.Start()

	apiSrv := api.NewServer(st, mgr, web.StaticFS())
	handler := apiSrv.Handler()

	var httpSrv *http.Server
	if *listenAddr != "" {
		httpSrv = &http.Server{Addr: *listenAddr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Printf("CyuFastStart %s listening on http://%s", api.AppVersion, *listenAddr)
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("http server error: %v", err)
			}
		}()
	}

	var unixSrv *http.Server
	if *socketPath != "" {
		_ = os.Remove(*socketPath)
		ln, err := net.Listen("unix", *socketPath)
		if err != nil {
			log.Fatalf("listen unix socket %s: %v", *socketPath, err)
		}
		_ = os.Chmod(*socketPath, 0o666)
		unixSrv = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Printf("CyuFastStart %s unix gateway listening on %s (no TCP port)", api.AppVersion, *socketPath)
			if err := unixSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Printf("unix server error: %v", err)
			}
		}()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("shutting down CyuFastStart...")
	mgr.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if httpSrv != nil {
		_ = httpSrv.Shutdown(ctx)
	}
	if unixSrv != nil {
		_ = unixSrv.Shutdown(ctx)
		_ = os.Remove(*socketPath)
	}
}
