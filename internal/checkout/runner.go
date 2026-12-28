package checkout

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"porv/internal/cli"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

type RunResult struct {
	Directory string
	Result    verification.VerificationResult
}
type serviceProcess struct {
	command *exec.Cmd
	done    chan error
	log     *os.File
}

func stopServices(processes []*serviceProcess) {
	for _, p := range processes {
		_ = p.command.Process.Signal(syscall.SIGTERM)
	}
	done := make(chan struct{})
	go func() {
		for _, p := range processes {
			<-p.done
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		for _, p := range processes {
			_ = p.command.Process.Kill()
		}
		<-done
	}
	for _, p := range processes {
		_ = p.log.Close()
	}
}

func Run(ctx context.Context, scenario, output string, launch Launch) (run RunResult, err error) {
	if !ValidScenario(scenario) {
		return run, fmt.Errorf("Unknown scenario: %s", scenario)
	}
	if output == "" {
		output = ".demo-runs"
	}
	dir, err := createRun(output, scenario)
	if err != nil {
		return run, err
	}
	run.Directory = dir
	processes := []*serviceProcess{}
	services := []struct{ name, url string }{}
	trace := Export{ResourceSpans: []ResourceSpans{}}
	defer func() {
		if err != nil {
			trace.Porv.Complete = false
			_ = WriteJSON(filepath.Join(dir, "trace.json"), trace)
			_ = os.Remove(filepath.Join(dir, "result.json"))
			_ = os.WriteFile(filepath.Join(dir, "error.txt"), []byte(err.Error()), 0o644)
			err = fmt.Errorf("Demo failed; evidence was not declared complete. Artifacts: %s: %w", dir, err)
		}
		stopServices(processes)
	}()
	start := func(name string, urls Endpoints) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		data, _ := json.Marshal(urls)
		command := launch.Command("_service", name, dir, string(data))
		log, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			return "", err
		}
		command.Stderr = log
		if err = command.Start(); err != nil {
			log.Close()
			return "", err
		}
		p := &serviceProcess{command, make(chan error, 1), log}
		processes = append(processes, p)
		go func() { p.done <- command.Wait() }()
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if data, err := os.ReadFile(filepath.Join(dir, name+".ready.json")); err == nil {
				var ready Ready
				if err = decode(data, &ready); err != nil {
					return "", err
				}
				u, e := url.Parse(ready.URL)
				if e != nil || u.Scheme != "http" || u.Host == "" {
					return "", fmt.Errorf("Invalid readiness URL")
				}
				services = append(services, struct{ name, url string }{name, ready.URL})
				return ready.URL, nil
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case e := <-p.done:
				p.done <- e
				return "", fmt.Errorf("%s exited during startup; see %s/%s.log", name, dir, name)
			case <-timer.C:
				return "", fmt.Errorf("%s startup timed out", name)
			case <-ticker.C:
			}
		}
	}
	payment, err := start("payment", Endpoints{})
	if err != nil {
		return run, err
	}
	stock, err := start("stock", Endpoints{})
	if err != nil {
		return run, err
	}
	shipping, err := start("shipping", Endpoints{})
	if err != nil {
		return run, err
	}
	checkout, err := start("checkout", Endpoints{payment, stock, shipping})
	if err != nil {
		return run, err
	}
	orderID := RandomID()
	if err = WriteJSON(filepath.Join(dir, "run.json"), map[string]string{"scenario": scenario, "orderId": orderID}); err != nil {
		return run, err
	}
	if _, err = Post(ctx, checkout, Operation{orderID, strings.ReplaceAll(RandomID(), "-", ""), []string{}, scenario}); err != nil {
		return run, err
	}
	for _, s := range services {
		fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, e := http.NewRequestWithContext(fetchCtx, "GET", s.url+"/export", nil)
		if e != nil {
			cancel()
			return run, e
		}
		response, e := http.DefaultClient.Do(req)
		if e != nil {
			cancel()
			return run, e
		}
		data, e := io.ReadAll(response.Body)
		response.Body.Close()
		cancel()
		if e != nil {
			return run, e
		}
		if response.StatusCode != 200 {
			return run, fmt.Errorf("%s: refused completeness assertion", s.name)
		}
		var exported Export
		if e = decode(data, &exported); e != nil {
			return run, e
		}
		if exported.Porv.DroppedEvents < 0 || exported.ResourceSpans == nil {
			return run, fmt.Errorf("Invalid telemetry export")
		}
		trace.Porv.DroppedEvents += exported.Porv.DroppedEvents
		trace.ResourceSpans = append(trace.ResourceSpans, exported.ResourceSpans...)
	}
	if err = ctx.Err(); err != nil {
		return run, err
	}
	trace.Porv.Complete = trace.Porv.DroppedEvents == 0
	if err = WriteJSON(filepath.Join(dir, "trace.json"), trace); err != nil {
		return run, err
	}
	data, err := cli.JSON(trace, false)
	if err != nil {
		return run, err
	}
	t, err := traces.ParseTrace(data)
	if err != nil {
		return run, err
	}
	p, err := Protocol()
	if err != nil {
		return run, err
	}
	run.Result = verification.Verify(p, t)
	if err = ctx.Err(); err != nil {
		return run, err
	}
	err = os.WriteFile(filepath.Join(dir, "result.json"), []byte(cli.FormatResult(run.Result, "json")), 0o644)
	return run, err
}

// ServiceCommand handles private subprocess entrypoints shared by demo/evaluation.
func ServiceCommand(ctx context.Context, args []string) (bool, error) {
	if len(args) == 0 || args[0] != "_service" {
		return false, nil
	}
	if len(args) != 4 {
		return true, fmt.Errorf("Invalid service arguments")
	}
	var urls Endpoints
	if err := decode([]byte(args[3]), &urls); err != nil {
		return true, err
	}
	if args[1] == "checkout" {
		for _, s := range []string{urls.Payment, urls.Stock, urls.Shipping} {
			u, err := url.Parse(s)
			if err != nil || u.Scheme != "http" || u.Host == "" {
				return true, fmt.Errorf("Invalid service endpoints")
			}
		}
	}
	return true, Serve(ctx, args[1], args[2], urls)
}

// Launch lets tests run subprocess helpers without requiring installed binaries.
type Launch struct {
	Executable string
	Prefix     []string
}

func (l Launch) Command(args ...string) *exec.Cmd {
	return exec.Command(l.Executable, append(append([]string{}, l.Prefix...), args...)...)
}

func DefaultLaunch() Launch {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return Launch{Executable: path}
}

func createRun(root, name string) (string, error) {
	dir, err := filepath.Abs(filepath.Join(root, name+"-"+RandomID()))
	if err != nil {
		return "", err
	}
	for _, sub := range []string{"databases", "telemetry"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func WriteJSON(path string, value any) error {
	data, err := cli.JSON(value, true)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func OpenStore(path, name string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = Initialize(db, name); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func transaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func mutate(db *sql.DB, query string, args ...any) error {
	return transaction(db, func(tx *sql.Tx) error { _, err := tx.Exec(query, args...); return err })
}

func execute(
	ctx context.Context,
	name string,
	db *sql.DB,
	t *Telemetry,
	input Operation,
	urls Endpoints,
) (Receipt, error) {
	switch name {
	case "checkout":
		return executeCheckout(ctx, db, t, input, urls)
	case "payment":
		return executePayment(ctx, db, t, input)
	case "stock":
		return executeStock(ctx, db, t, input)
	case "shipping":
		return executeShipping(db, t, input)
	}
	return Receipt{}, fmt.Errorf("Unknown service: %s", name)
}

func Initialize(db *sql.DB, name string) error {
	switch name {
	case "checkout":
		return initializeCheckout(db)
	case "payment":
		return initializePayment(db)
	case "stock":
		return initializeStock(db)
	case "shipping":
		return initializeShipping(db)
	}
	return fmt.Errorf("Unknown service: %s", name)
}

func Serve(ctx context.Context, name, dir string, urls Endpoints) error {
	db, err := OpenStore(filepath.Join(dir, "databases", name+".sqlite"), name)
	if err != nil {
		return err
	}
	defer db.Close()
	telemetry := &Telemetry{Service: name}
	var mu sync.Mutex
	active, failed, sealed := false, false, false
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/export" {
			mu.Lock()
			defer mu.Unlock()
			if active || failed {
				http.Error(w, "Evidence is not complete", 409)
				return
			}
			sealed = true
			data := telemetry.Export()
			if err := WriteJSON(filepath.Join(dir, "telemetry", name+".json"), data); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(data)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/execute" {
			http.NotFound(w, r)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "Invalid JSON", 400)
			return
		}
		var input Operation
		if err = decode(data, &input); err == nil {
			err = input.Validate()
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		mu.Lock()
		if active || sealed || failed {
			mu.Unlock()
			http.Error(w, "Service busy or closed", 409)
			return
		}
		active = true
		mu.Unlock()
		receipt, err := execute(ctx, name, db, telemetry, input, urls)
		mu.Lock()
		active = false
		if err != nil {
			failed = true
		}
		mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(receipt)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	path := filepath.Join(dir, name+".ready.json")
	if err = WriteJSON(path+".tmp", Ready{"http://" + listener.Addr().String()}); err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		server.Close()
		<-done
		return err
	}
	select {
	case <-ctx.Done():
		server.Close()
		<-done
		return nil
	case err = <-done:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}
