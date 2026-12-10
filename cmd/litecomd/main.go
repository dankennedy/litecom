// Command litecomd is the litecom server.
//
// Configuration comes from the environment:
//
//	LITECOM_ADDR        listen address (default ":8080")
//	LITECOM_DATA_DIR    directory for the database and files (default "./data")
//	LITECOM_PUBLIC_URL  base URL people use to reach the server, for setup and invite links
//	                    (default "http://localhost" plus the listen port)
//	LITECOM_TLS_CERT, LITECOM_TLS_KEY
//	                    certificate and key files; without them the server speaks plain HTTP and
//	                    expects a TLS-terminating proxy in front (decision 0009)
//	LITECOM_SMTP_ADDR, LITECOM_SMTP_USERNAME, LITECOM_SMTP_PASSWORD, LITECOM_SMTP_FROM
//	                    optional relay for invite emails (decision 0010)
//	LITECOM_DEFAULT_CHANNEL
//	                    the public channel everyone is in and cannot leave (default general;
//	                    set it empty for none)
//	LITECOM_RETENTION_DAYS
//	                    default message retention in days for channels without their own
//	                    setting (default 0: keep everything)
//	LITECOM_MAX_UPLOAD_MB
//	                    largest file upload in megabytes (default 25)
//	LITECOM_GIPHY_API_KEY
//	                    enables /giphy (needs internet access)
//	LITECOM_CALLS       "off" turns voice and video calls off (default on)
//	LITECOM_CALL_MAX_PARTICIPANTS
//	                    most people in one call (default 25)
//	LITECOM_RTC_UDP_PORT
//	                    UDP port for call media (default: the number of the HTTP port)
//	LITECOM_RTC_TCP_PORT
//	                    TCP port for call media on networks that block UDP (default 8081;
//	                    "off" for none)
//	LITECOM_RTC_PUBLIC_IPS
//	                    comma-separated addresses clients should send call media to, for a
//	                    server behind NAT or in a container (default: the interface addresses)
//
// "litecomd healthcheck" probes a running server's /healthz and exits non-zero on failure; the
// container image uses it because the image has no shell or curl.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dankennedy/litecom/internal/auth"
	"github.com/dankennedy/litecom/internal/blob"
	"github.com/dankennedy/litecom/internal/chat"
	"github.com/dankennedy/litecom/internal/mail"
	"github.com/dankennedy/litecom/internal/passkey"
	"github.com/dankennedy/litecom/internal/rtc"
	"github.com/dankennedy/litecom/internal/server"
	"github.com/dankennedy/litecom/internal/store/sqlite"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	addr := env("LITECOM_ADDR", ":8080")

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(log, addr, env("LITECOM_DATA_DIR", "./data")); err != nil {
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, addr, dataDir string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return err
	}
	st, err := sqlite.Open(ctx, filepath.Join(dataDir, "litecom.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	publicURL := os.Getenv("LITECOM_PUBLIC_URL")
	if publicURL == "" {
		_, port, _ := net.SplitHostPort(addr)
		publicURL = "http://localhost:" + port
	}
	authCfg := auth.Config{PublicURL: publicURL, Log: log}
	if smtpAddr := os.Getenv("LITECOM_SMTP_ADDR"); smtpAddr != "" {
		authCfg.Mailer = &mail.SMTP{
			Addr:     smtpAddr,
			Username: os.Getenv("LITECOM_SMTP_USERNAME"),
			Password: os.Getenv("LITECOM_SMTP_PASSWORD"),
			From:     os.Getenv("LITECOM_SMTP_FROM"),
		}
	}
	authService := auth.New(st, authCfg)
	if _, err := authService.PrepareSetup(ctx); err != nil {
		return err
	}

	blobs, err := blob.NewDir(filepath.Join(dataDir, "blobs"))
	if err != nil {
		return err
	}

	media := startMedia(log, addr)
	chatService, err := chat.New(ctx, st, authService, chat.Config{Blobs: blobs, Version: server.Version, Log: log, PublicURL: publicURL, GiphyAPIKey: os.Getenv("LITECOM_GIPHY_API_KEY"), DefaultRetentionDays: atoiOr(os.Getenv("LITECOM_RETENTION_DAYS"), 0), DefaultChannel: envOr("LITECOM_DEFAULT_CHANNEL", "general"),
		CallsDisabled: media == nil, MaxCallParticipants: atoiOr(os.Getenv("LITECOM_CALL_MAX_PARTICIPANTS"), 0), Media: mediaServer(media)})
	if err != nil {
		return err
	}
	if media != nil {
		media.SetSink(chatService.MediaEvents())
		defer media.Close()
	}

	passkeys, err := passkey.New(st, authService, publicURL)
	if err != nil {
		log.Warn("passkeys are off; set LITECOM_PUBLIC_URL to the server's https URL with a domain name to enable them", "reason", err)
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           server.New(server.Deps{Store: st, Auth: authService, Chat: chatService, Blobs: blobs, Passkeys: passkeys, Log: log, MaxUploadBytes: maxUploadBytes()}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	certFile, keyFile := os.Getenv("LITECOM_TLS_CERT"), os.Getenv("LITECOM_TLS_KEY")
	errc := make(chan error, 1)
	if certFile != "" && keyFile != "" {
		go func() { errc <- httpServer.ListenAndServeTLS(certFile, keyFile) }()
	} else {
		log.Warn("TLS is not configured; serving plain HTTP, which is only safe behind a TLS-terminating proxy or on a trusted network")
		go func() { errc <- httpServer.ListenAndServe() }()
	}
	log.Info("litecom started", "addr", addr, "public_url", publicURL, "data_dir", dataDir, "tls", certFile != "", "version", server.Version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	// WebSocket connections are hijacked, so http.Server.Shutdown does not wait for or close them.
	chatService.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func healthcheck(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := http.Client{Timeout: 3 * time.Second}
	res, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %d", res.StatusCode)
	}
	return nil
}

// envOr is the variable's value, or fallback when it is unset (set but empty stays empty).
func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func atoiOr(s string, fallback int) int {
	if n, err := strconv.Atoi(s); err == nil && n >= 0 {
		return n
	}
	return fallback
}

func maxUploadBytes() int64 {
	mb, err := strconv.Atoi(os.Getenv("LITECOM_MAX_UPLOAD_MB"))
	if err != nil || mb <= 0 {
		mb = 25
	}
	return int64(mb) << 20
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// startMedia opens the call media relay, or returns nil with calls off: when an admin turned
// them off, or when the media ports cannot be opened (chat keeps working without calls).
func startMedia(log *slog.Logger, addr string) *rtc.SFU {
	if strings.EqualFold(os.Getenv("LITECOM_CALLS"), "off") {
		log.Info("calls are off (LITECOM_CALLS=off)")
		return nil
	}
	_, httpPort, _ := net.SplitHostPort(addr)
	cfg := rtc.Config{UDPPort: atoiOr(envOr("LITECOM_RTC_UDP_PORT", httpPort), 8080), TCPPort: 8081, Log: log}
	if v := os.Getenv("LITECOM_RTC_TCP_PORT"); strings.EqualFold(v, "off") {
		cfg.TCPPort = -1
	} else if v != "" {
		cfg.TCPPort = atoiOr(v, 8081)
	}
	for _, ip := range strings.Split(os.Getenv("LITECOM_RTC_PUBLIC_IPS"), ",") {
		if ip = strings.TrimSpace(ip); ip != "" {
			cfg.PublicIPs = append(cfg.PublicIPs, ip)
		}
	}
	sfu, err := rtc.New(cfg)
	if err != nil {
		log.Error("calls are off: the media relay could not start", "error", err)
		return nil
	}
	attrs := []any{"udp", sfu.UDPAddr().String(), "tcp", "off", "public_ips", cfg.PublicIPs}
	if a := sfu.TCPAddr(); a != nil {
		attrs[3] = a.String()
	}
	if len(cfg.PublicIPs) == 0 {
		attrs = append(attrs, "note", "clients are offered this machine's interface addresses; set LITECOM_RTC_PUBLIC_IPS behind NAT or in a container")
	}
	log.Info("call media relay started", attrs...)
	return sfu
}

// mediaServer avoids handing chat a typed nil, which would not compare equal to nil.
func mediaServer(sfu *rtc.SFU) chat.MediaServer {
	if sfu == nil {
		return nil
	}
	return sfu
}
