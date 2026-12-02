package ociplugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const usage = `Usage: ah-backup-oci serve --target oci://host[:port]/namespace/repository[:tag]
       ah-backup-oci version
       ah-backup-oci --help
`

// RunCLI runs the standalone OCI transport or the embedded Harbor entry point.
func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 2 && args[0] == "serve" && (args[1] == "-h" || args[1] == "--help"):
		fmt.Fprint(stdout, usage)
		return 0
	case len(args) == 1 && args[0] == "version":
		fmt.Fprintln(stdout, "ah-backup-oci protocol 1")
		return 0
	case len(args) != 3 || args[0] != "serve" || args[1] != "--target":
		fmt.Fprint(stderr, usage)
		return 2
	}
	t, err := parseTarget(args[2])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	return serve(t, stdin, stdout, stderr)
}

func serve(t target, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(stderr, "cannot listen on loopback")
		return 1
	}
	defer listener.Close()
	var random [32]byte
	rand.Read(random[:])

	secret := hex.EncodeToString(random[:])
	r := newRegistry(t)
	defer r.client.CloseIdleConnections()
	s := newStore(r)
	server := &http.Server{
		Handler:           restServer{store: s, secret: secret},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       registryTimeout,
		IdleTimeout:       time.Minute,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	handshake := struct {
		Version int    `json:"version"`
		RESTURL string `json:"rest_url"`
	}{
		Version: 1,
		RESTURL: (&url.URL{Scheme: "http", Host: listener.Addr().String(), Path: "/", User: url.UserPassword("harbor", secret)}).String(),
	}
	exit := 0
	if err := json.NewEncoder(stdout).Encode(handshake); err != nil {
		fmt.Fprintln(stderr, "cannot write OCI plugin handshake")
		exit = 1
	} else {
		eof := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, stdin)
			eof <- err
		}()
		select {
		case err := <-eof:
			if err != nil {
				fmt.Fprintln(stderr, "cannot read OCI plugin stdin")
				exit = 1
			}
		case <-ctx.Done():
		case err := <-serveDone:
			if !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(stderr, "OCI plugin listener failed")
				exit = 1
			}
		}
	}
	if err := server.Shutdown(context.Background()); err != nil {
		fmt.Fprintln(stderr, "OCI plugin HTTP shutdown failed")
		exit = 1
	}
	if err := s.close(); err != nil {
		fmt.Fprintln(stderr, err)
		exit = 1
	}
	return exit
}
