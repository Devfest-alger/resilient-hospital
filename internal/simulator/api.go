package simulator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// maxBody bounds a request body. The largest real one is a few bytes.
const maxBody = 4 << 10

// API is the simulator's HTTP interface, for this computer only.
type API struct {
	Ctl *Controller
	// Port is the port it listens on, to check Host and Origin.
	Port int
	// Demo is the configuration's demo: true. GET /api/demo reports it, so a
	// scenario runner (#122) can refuse anything else. False by default.
	Demo bool
	// Page is the folder of the built simulation screen (#121), served at /
	// behind the same checks as the API. Empty: no page.
	Page string
}

// Handler returns every route behind the checks that keep other sites and
// other machines out.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/setup", a.setup)
	mux.HandleFunc("GET /api/demo", func(w http.ResponseWriter, r *http.Request) { answer(w, map[string]bool{"demo": a.Demo}) })
	mux.HandleFunc("GET /api/actions", func(w http.ResponseWriter, r *http.Request) { answer(w, a.Ctl.Log.Entries()) })
	mux.HandleFunc("GET /api/events", a.events)
	mux.HandleFunc("GET /api/check/duplicates", func(w http.ResponseWriter, r *http.Request) {
		got, err := a.Ctl.Duplicates(r.Context())
		a.done(w, got, err)
	})
	mux.HandleFunc("POST /api/hospitals/{h}/{action}", func(w http.ResponseWriter, r *http.Request) {
		h := r.PathValue("h")
		switch r.PathValue("action") {
		case "stop":
			a.done(w, "ok", a.Ctl.StopHospital(r.Context(), h))
		case "start":
			a.done(w, "ok", a.Ctl.StartHospital(r.Context(), h))
		case "delete":
			var body struct {
				Confirm string `json:"confirm"`
			}
			if !a.decode(w, r, &body) {
				return
			}
			a.done(w, "ok", a.Ctl.DeleteHospital(r.Context(), h, body.Confirm))
		default:
			a.done(w, nil, ErrUnknown)
		}
	})
	mux.HandleFunc("POST /api/hospitals/{h}/nodes/{n}/{action}", func(w http.ResponseWriter, r *http.Request) {
		h, n := r.PathValue("h"), r.PathValue("n")
		switch r.PathValue("action") {
		case "stop":
			a.done(w, "ok", a.Ctl.StopNode(r.Context(), h, n))
		case "start":
			a.done(w, "ok", a.Ctl.StartNode(r.Context(), h, n))
		case "power-cut":
			a.done(w, "ok", a.Ctl.PowerCut(r.Context(), h, n))
		default:
			a.done(w, nil, ErrUnknown)
		}
	})
	mux.HandleFunc("POST /api/links/{a}/{b}/{action}", func(w http.ResponseWriter, r *http.Request) {
		x, y := r.PathValue("a"), r.PathValue("b")
		switch r.PathValue("action") {
		case "cut":
			a.done(w, "ok", a.Ctl.CutHospitals(r.Context(), x, y))
		case "restore":
			a.done(w, "ok", a.Ctl.RestoreHospitals(r.Context(), x, y))
		case "delay":
			var body struct {
				Milliseconds int `json:"milliseconds"`
			}
			if !a.decode(w, r, &body) {
				return
			}
			a.done(w, "ok", a.Ctl.DelayHospitals(r.Context(), x, y, body.Milliseconds))
		case "loss":
			var body struct {
				Percent int `json:"percent"`
			}
			if !a.decode(w, r, &body) {
				return
			}
			a.done(w, "ok", a.Ctl.LossHospitals(r.Context(), x, y, body.Percent))
		default:
			a.done(w, nil, ErrUnknown)
		}
	})
	mux.HandleFunc("POST /api/hospitals/{h}/links/{x}/{y}/{action}", func(w http.ResponseWriter, r *http.Request) {
		h, x, y := r.PathValue("h"), r.PathValue("x"), r.PathValue("y")
		switch r.PathValue("action") {
		case "cut":
			a.done(w, "ok", a.Ctl.CutDepartments(r.Context(), h, x, y))
		case "restore":
			a.done(w, "ok", a.Ctl.RestoreDepartments(r.Context(), h, x, y))
		default:
			a.done(w, nil, ErrUnknown)
		}
	})
	if a.Page != "" {
		mux.Handle("GET /", page(a.Page))
	}
	return a.guard(mux)
}

// pagePolicy lets the screen load only its own files and call only this
// API: no inline script, no other site, no framing.
const pagePolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; " +
	"connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// page serves the built screen's files from dir. It never lists a folder and
// never answers for /api: an unknown route there stays a 404 of the API.
func page(dir string) http.Handler {
	files := http.FileServerFS(os.DirFS(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") || (p != "/" && strings.HasSuffix(p, "/")) {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", pagePolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

// guard refuses, before any route runs:
//   - a client that is not on this computer;
//   - a Host that is not 127.0.0.1 or localhost with our port (DNS rebinding);
//   - a request from another site or port (CSRF), by Origin and Sec-Fetch-Site;
//   - a POST that is not JSON, which a plain HTML form cannot send;
//   - a body over maxBody.
func (a *API) guard(next http.Handler) http.Handler {
	port := strconv.Itoa(a.Port)
	hosts := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ap, err := netip.ParseAddrPort(r.RemoteAddr); err != nil || !ap.Addr().Unmap().IsLoopback() {
			refuse(w, http.StatusForbidden, "this computer only")
			return
		}
		if !hosts[r.Host] {
			refuse(w, http.StatusForbidden, "unknown host")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			refuse(w, http.StatusForbidden, "other origin")
			return
		}
		if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" && s != "none" {
			refuse(w, http.StatusForbidden, "other site")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if ct := r.Header.Get("Content-Type"); ct != "" {
				if mt, _, err := mime.ParseMediaType(ct); err != nil || mt != "application/json" {
					refuse(w, http.StatusUnsupportedMediaType, "send JSON")
					return
				}
			} else if r.ContentLength != 0 {
				refuse(w, http.StatusUnsupportedMediaType, "send JSON")
				return
			}
			if r.ContentLength > maxBody {
				refuse(w, http.StatusRequestEntityTooLarge, "body too large")
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			refuse(w, http.StatusRequestEntityTooLarge, "body too large")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		next.ServeHTTP(w, r)
	})
}

func (a *API) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			refuse(w, http.StatusRequestEntityTooLarge, "body too large")
		} else {
			refuse(w, http.StatusBadRequest, "body must be JSON")
		}
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		refuse(w, http.StatusBadRequest, "one JSON value required")
		return false
	}
	return true
}

func (a *API) done(w http.ResponseWriter, data any, err error) {
	switch {
	case err == nil:
		answer(w, data)
	case errors.Is(err, ErrUnknown):
		refuse(w, http.StatusNotFound, "not in the demo setup")
	case errors.Is(err, ErrBadRequest):
		refuse(w, http.StatusBadRequest, err.Error())
	default:
		// Local only: the podman error helps the person running the demo.
		refuse(w, http.StatusBadGateway, err.Error())
	}
}

func answer(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"data": data, "error": nil})
}

func refuse(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"data": nil, "error": map[string]string{"message": msg}})
}

// setup lists hospitals, nodes and departments, with each container's state.
func (a *API) setup(w http.ResponseWriter, r *http.Request) {
	all, err := a.Ctl.Containers(r.Context())
	if err != nil {
		a.done(w, nil, err)
		return
	}
	type node struct {
		Name      string `json:"name"`
		Container string `json:"container"`
		State     string `json:"state"`
	}
	type hospital struct {
		Name    string   `json:"name"`
		Nebula  string   `json:"nebula,omitempty"`
		Nodes   []node   `json:"nodes"`
		Volumes []string `json:"volumes"`
	}
	var out []hospital
	for _, name := range a.Ctl.Topo.Names() {
		h := a.Ctl.Topo.Hospitals[name]
		got := hospital{Name: name, Nebula: h.Nebula, Volumes: h.Volumes}
		for _, n := range h.NodeNames() {
			c, ok := all[h.Nodes[n].Service]
			if !ok {
				c = Container{State: "missing"}
			}
			got.Nodes = append(got.Nodes, node{Name: n, Container: c.Name, State: c.State})
		}
		out = append(out, got)
	}
	answer(w, out)
}

// events is the live stream, as server-sent events. At most the hub's
// number of clients at once; the next one gets 503.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	events, cancel, ok := a.Ctl.Hub.Subscribe()
	if !ok {
		refuse(w, http.StatusServiceUnavailable, "too many streams open")
		return
	}
	defer cancel()
	rc := http.NewResponseController(w)
	// The server's read timeout is for requests, not for a stream that stays open.
	_ = rc.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		var chunk []byte
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			chunk = []byte(": still here\n\n")
		case e := <-events:
			raw, err := json.Marshal(e)
			if err != nil {
				continue
			}
			chunk = fmt.Appendf(nil, "event: %s\ndata: %s\n\n", e.Type, raw)
		}
		// A client that stops reading loses its slot instead of holding it.
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := w.Write(chunk); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// Run is the program: it reads the configuration, refuses unless demo is
// true, reads the demo setup, then serves on 127.0.0.1 until ctx ends.
// listening is called with the address once it listens.
func Run(ctx context.Context, path string, podman Runner, listening func(net.Addr)) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	topo, err := LoadTopology(cfg.Compose)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", cfg.Listen)
	if err != nil {
		return err
	}
	addr := l.Addr().(*net.TCPAddr)
	if !addr.IP.IsLoopback() {
		l.Close()
		return fmt.Errorf("listening on %v, which is not this computer only", addr)
	}
	log, err := OpenActionLog(cfg.Actions)
	if err != nil {
		l.Close()
		return err
	}
	defer log.Close()
	ctl := &Controller{Topo: topo, Podman: podman, Log: log, Hub: NewHub(maxStreams)}
	srv := &http.Server{
		Handler:           (&API{Ctl: ctl, Port: addr.Port, Demo: *cfg.Demo, Page: cfg.Page}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    8 << 10,
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// Streams end with ctx, so a shutdown does not wait for them.
	srv.BaseContext = func(net.Listener) context.Context { return ctx }
	watched := make(chan struct{})
	go func() {
		(&Watcher{Ctl: ctl, Screens: cfg.Screens}).Run(ctx)
		close(watched)
	}()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	if listening != nil {
		listening(addr)
	}
	err = srv.Serve(l)
	stop()
	<-watched
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// maxStreams is how many event streams may be open at once.
const maxStreams = 8
