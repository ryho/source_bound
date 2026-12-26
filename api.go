package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	apiv1 "sourcebound/api/v1"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	maxMetadataBytes = 4 << 10
	maxScanPixels    = 20_000_000
	maxScanDimension = 10_000
)

//go:embed site/*
var siteFiles embed.FS

func serve(address string) error {
	startup, cancelStartup := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStartup()
	jobs, err := openApplication(startup)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		jobs.run(ctx, githubArchiveClient())
	}()

	var fulfillmentDone chan struct{}
	if jobs.checkout != nil && jobs.checkout.lulu != nil {
		fulfillmentDone = make(chan struct{})
		go func() {
			defer close(fulfillmentDone)
			jobs.runFulfillment(ctx)
		}()
	}

	server := &http.Server{
		Addr:              address,
		Handler:           apiHandler(jobs),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()
	err = server.Serve(listener)
	stop()
	<-shutdownDone
	<-workerDone
	if fulfillmentDone != nil {
		<-fulfillmentDone
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func apiHandler(jobs *repositoryJobs) http.Handler {
	mux := http.NewServeMux()
	frontend, _ := fs.Sub(siteFiles, "site")
	static := http.FileServer(http.FS(frontend))
	mux.Handle("GET /{$}", static)
	for _, asset := range []string{"index.html", "home.css", "featured.html", "faq.html", "contact.html", "contact.js", "checkout.html", "checkout.js", "recover.js", "app.js", "config.js", "featured.js", "footer.css", "footer.js", "style.css", "snapshot.html", "order.html", "repository.html", "favicon.svg", "apple-touch-icon.png", "apple-touch-icon-120x120.png", "apple-touch-icon-152x152.png", "apple-touch-icon-167x167.png", "apple-touch-icon-1024x1024.png"} {
		mux.Handle("GET /"+asset, static)
	}
	for _, sample := range []string{"recovery-sample.pdf", "simulated-scans.pdf", "04-calibration.jpg", "05-contents.jpg", "06-source.jpg"} {
		mux.Handle("GET /sample/"+sample, static)
	}
	mux.HandleFunc("POST /v1/recover-book", recoverBookHTTP)
	if jobs != nil {
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := jobs.store.ping(ctx); err != nil {
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		jobs.routes(mux)
	}
	allowed := map[string]bool{}
	for _, origin := range strings.Split(os.Getenv("SOURCEBOUND_CORS_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			allowed[origin] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && allowed[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	writeProtoJSON(w, status, &apiv1.Error{Message: message})
}

func writeProtoJSON(w http.ResponseWriter, status int, message proto.Message) {
	data, err := protojson.Marshal(message)
	if err != nil {
		data = []byte(`{"message":"request failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeFileResponse(w http.ResponseWriter, mediaType, filename string, data []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	_, _ = w.Write(data)
}

func openApplication(ctx context.Context) (*repositoryJobs, error) {
	var jobs *repositoryJobs
	var err error
	db, openErr := openDynamo(ctx)
	err = openErr
	jobs = &repositoryJobs{store: db, github: githubArchiveClient()}
	if err != nil {
		return nil, err
	}

	if bucket := os.Getenv("SOURCEBOUND_S3_BUCKET"); bucket != "" {
		jobs.artifacts, err = openS3Artifacts(ctx, bucket)
		if err != nil {
			return nil, err
		}
	}
	if jobs.artifacts == nil {
		dir := os.Getenv("SOURCEBOUND_ARTIFACT_DIR")
		if dir == "" {
			dir = ".sourcebound/artifacts"
		}
		if os.Getenv("SOURCEBOUND_DYNAMODB_ENDPOINT") == "" {
			return nil, errors.New("AWS DynamoDB requires SOURCEBOUND_S3_BUCKET")
		}
		jobs.artifacts = &localArtifacts{dir: dir}
	}
	settings, err := applicationSettings(ctx)
	if err != nil {
		return nil, err
	}
	jobs.checkout, err = loadCheckoutSettings(settings)
	if err != nil {
		return nil, err
	}
	jobs.enforceLicense = os.Getenv("SOURCEBOUND_ENFORCE_LICENSE") == "true"
	jobs.adminPassword = settings("SOURCEBOUND_ADMIN_PASSWORD")
	if jobs.adminPassword != "" && !adminPasswordValid(jobs.adminPassword) {
		return nil, errors.New("SOURCEBOUND_ADMIN_PASSWORD must have at least 20 characters")
	}

	return jobs, nil
}
