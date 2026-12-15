// Command hc-bridge serves herdr-core sessions to the reMarkable hc-dash backend.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	home, _ := os.UserHomeDir()
	hc := flag.String("hc", filepath.Join(home, ".local/bin/herdr-core"), "herdr-core binary")
	listen := flag.String("listen", "127.0.0.1:8765", "TCP listen address (loopback only)")
	interval := flag.Duration("screen-interval", defaultScreenInterval, "terminal.read poll interval for an open page")
	transcribeCmd := flag.String("transcribe-cmd", "", "executable that gets the ink PNG path as argv[1] and prints the text (default: built-in claude -p command)")
	tailnet := flag.String("listen-tailnet", "", "extra listen address on the tailnet, e.g. <mac-tailnet-ip>:8765 (needs -allow-peer)")
	allowPeer := flag.String("allow-peer", "", "comma-separated peer IPs allowed on -listen-tailnet (the tablet)")
	demo := flag.Bool("demo", false, "serve fake sessions and screens; do not connect to herdr-core")
	tokenFile := flag.String("token-file", filepath.Join(home, ".config/hc-bridge/token"), "token file")
	flag.Parse()

	if err := checkLoopback(*listen); err != nil {
		log.Fatalf("-listen: %v", err)
	}
	var allowed map[string]bool
	if *tailnet != "" {
		var err error
		if allowed, err = parsePeers(*allowPeer); err != nil {
			log.Fatalf("-listen-tailnet needs -allow-peer: %v", err)
		}
		if err := checkTailnet(*tailnet); err != nil {
			log.Fatalf("-listen-tailnet: %v", err)
		}
	}
	token, err := loadToken(*tokenFile)
	if err != nil {
		log.Fatalf("token: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	src := newSource(ctx, *demo, func() (*rpcConn, error) { return spawnHC(*hc) })
	if *demo {
		log.Printf("hc-bridge demo mode: fake sessions, herdr-core is not used")
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	log.Printf("hc-bridge listening on %s", ln.Addr())
	srv := NewServer(token, src, *interval)
	srv.transcribe = commandTranscriber(*transcribeCmd)
	srv.Start(ctx)
	if *tailnet != "" {
		// A tailnet that is down must not stop the USB listener, so this one retries on its own.
		go srv.serveRetry(ctx, "tailnet, peers "+*allowPeer, func() (net.Listener, error) { return listenTailnet(*tailnet, allowed) })
	}
	if err := srv.serveListener(ctx, ln); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
