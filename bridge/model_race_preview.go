package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

func (*modelRace) PreviewSVG(output string) error {
	page, err := modelRaceSVGPage(output)
	if err != nil {
		return err
	}
	opener, err := browserOpener()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	path := "/" + rand.Text()
	served := make(chan struct{})
	var once sync.Once
	server := &http.Server{
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != path || r.Host != listener.Addr().String() {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; base-uri 'none'; frame-ancestors 'none'; sandbox")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = io.WriteString(w, page)
			once.Do(func() { close(served) })
		}),
	}
	go func() { _ = server.Serve(listener) }()
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		select {
		case <-served:
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, opener, "http://"+listener.Addr().String()+path).Run(); err != nil {
		_ = server.Close()
		once.Do(func() { close(served) })
		return errors.New("could not open the SVG preview in a browser on this host")
	}
	return nil
}

func extractModelRaceSVG(output string) (string, error) {
	output = strings.TrimSpace(output)
	if len(output) > modelRaceResponseLimit {
		return "", errors.New("SVG exceeds the Race preview limit")
	}
	if strings.HasPrefix(output, "```") && strings.HasSuffix(output, "```") {
		_, body, ok := strings.Cut(output, "\n")
		if ok {
			output = strings.TrimSpace(strings.TrimSuffix(body, "```"))
		}
	}
	if err := validateModelRaceSVG(output); err != nil {
		return "", err
	}
	return output, nil
}

func modelRaceSVGDataURL(output string) (string, bool) {
	svg, err := extractModelRaceSVG(output)
	if err != nil {
		return "", false
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)), true
}

func modelRaceSVGPage(output string) (string, error) {
	svg, err := extractModelRaceSVG(output)
	if err != nil {
		return "", err
	}
	// Image mode prevents SVG scripts and external resource requests. Keep all
	// model content in the image's base64 data URL, outside the HTML markup.
	return fmt.Sprintf(`<!doctype html><meta charset="utf-8"><title>Model Race SVG preview</title><img alt="Model Race result" src="data:image/svg+xml;base64,%s" width="100%%">`,
		base64.StdEncoding.EncodeToString([]byte(svg))), nil
}

func validateModelRaceSVG(output string) error {
	decoder := xml.NewDecoder(strings.NewReader(output))
	depth := 0
	root := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) && root && depth == 0 {
			return nil
		}
		if err != nil {
			return errors.New("model output is not a complete SVG")
		}
		switch elem := token.(type) {
		case xml.Directive, xml.ProcInst:
			// A plain XML declaration is allowed before the SVG root.
			if pi, ok := token.(xml.ProcInst); !ok || root || pi.Target != "xml" {
				return errors.New("SVG contains an unsupported XML directive")
			}
		case xml.StartElement:
			if depth == 0 {
				if root || elem.Name.Local != "svg" || elem.Name.Space != "http://www.w3.org/2000/svg" {
					return errors.New("model output is not a standalone SVG")
				}
				root = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(elem)) != "" {
				return errors.New("model output contains text outside the SVG")
			}
		}
	}
}
