---
name: go
description: >
  Comprehensive modern and idiomatic Go programming skill (spf13 + JetBrains Modern Go Guidelines).
  Covers core Go philosophy, package layout, interfaces, error handling, concurrency, testing,
  and version-specific modern idioms through Go 1.27 (slices, maps, iter, range-over-int, slog,
  ServeMux routing, synctest, atomic types, JSON omitzero/v2, generic methods, and stdlib features).
  Use whenever Go code is written, reviewed, debugged, or refactored — any .go file, go.mod, CLI tool,
  or web service, and whenever Go or golang is mentioned.
---

# Modern & Idiomatic Go: The Go Way

Comprehensive guide to idiomatic patterns, architectural design, and version-specific modern Go features (Go 1.0 through Go 1.27).

## When to Activate

- Writing new Go code or modifying existing Go code
- Reviewing or auditing Go code for idiomatic style and modern features
- Refactoring legacy Go patterns (e.g. manual loops, layer architectures, old stdlib workarounds)
- Designing Go packages, modules, interfaces, or APIs
- Choosing between standard library and third-party dependencies
- Any question about Go project structure, error handling, concurrency, or testing

## Go Version Awareness & Modern Guidelines

Always check the target Go version in `go.mod` (or `go.work`) before writing or refactoring Go code. Prefer modern idioms available for that Go version.

- **Offline Helper Scripts (in `scripts/`):**
  - List applicable guidelines for target version/file: `scripts/guidelines.sh list [--go-version <version> | --file-path <path>]`
  - Explain specific rule with code examples: `scripts/guidelines.sh explain <id...>` (or `scripts/explain.sh <id...>`)
- **Full reference:** See [`GUIDELINES.md`](./GUIDELINES.md) in this directory for comprehensive before/after examples.
- **Quick lookup:** Consult the version matrix below for immediate modern replacements.

---

## Modern Go Version Matrix (Go 1.13 – Go 1.27)

| Version | Feature / Idiom | Modern Replacement / Pattern | Replaces |
|---|---|---|---|
| **1.27** | Generic Methods | `func (s Set[T]) Map[U any](f func(T) U) []U` | Package-level generic helpers |
| **1.27** | JSON v2 | `import "encoding/json/v2"` | `encoding/json` (in new code) |
| **1.26** | Literal Pointer | `new(42)`, `new("value")`, `new(true)` | Helper func / local var address `&v` |
| **1.26** | Type-safe Error As | `errors.AsType[T](err)` | `var target *T; errors.As(err, &target)` |
| **1.25** | WaitGroup Helper | `wg.Go(func() { ... })` | `wg.Add(1)` + `go func() { defer wg.Done() ... }()` |
| **1.25** | Deterministic Concurrency Test | `synctest.Test(t, func(t *testing.T) { ... })` | `time.Sleep` in tests / flaky channels |
| **1.25** | Benchmark Loop | `for b.Loop() { ... }` | `for i := 0; i < b.N; i++ { ... }` |
| **1.24** | Test Context | `ctx := t.Context()` | `ctx, cancel := context.WithCancel(...)` |
| **1.24** | Iterator String Splitting | `for s := range strings.SplitSeq(str, sep)` | `for _, s := range strings.Split(...)` |
| **1.24** | JSON Omit Zero | `` `json:"field,omitzero"` `` | `` `json:"field,omitempty"` `` (flawed on structs/time) |
| **1.24** | Tool Tracking in `go.mod` | `go get -tool <pkg>` / `tool` directive | Blank imports in `tools.go` |
| **1.23** | Standard Iterators | `iter.Seq[T]`, `iter.Seq2[K, V]` | Custom slice return / channel streaming / `Next()` |
| **1.23** | Iterator Slice/Map Helpers | `slices.Collect()`, `slices.Sorted()`, `maps.Keys()`, `maps.Values()` | Manual collection loops |
| **1.22** | Range over Integer | `for i := range n` | `for i := 0; i < n; i++` |
| **1.22** | Loop Variable Per-Iteration | `for _, v := range items { go func() { v ... } }` | `v := v` inside loop |
| **1.22** | `net/http` Route Patterns | `mux.HandleFunc("GET /items/{id}", ...)` | Gorilla mux / chi for simple routing |
| **1.22** | Modern RNG | `import "math/rand/v2"`; `rand.IntN(n)` | `math/rand` with global seed |
| **1.22** | First Non-Zero Value | `cmp.Or(val, fallback)` | Ternary workarounds / chained `if == ""` |
| **1.22** | Generic Type Reflection | `reflect.TypeFor[T]()` | `reflect.TypeOf((*T)(nil)).Elem()` |
| **1.21** | Slices Package | `slices.Contains`, `slices.Sort`, `slices.Compact`, `slices.Reverse` | Manual loops / `sort.Slice` |
| **1.21** | Maps Package | `maps.Clone(m)`, `maps.DeleteFunc(m, fn)` | Manual map copy / delete loops |
| **1.21** | Built-in Min/Max | `min(a, b)`, `max(a, b)` | `if a < b { ... }` |
| **1.21** | Clear Built-in | `clear(m)`, `clear(s)` | Loop deletion / zeroing loops |
| **1.21** | Structured Logging | `import "log/slog"` | Third-party loggers / raw `log.Printf` |
| **1.21** | Context Detach / AfterFunc | `context.WithoutCancel(ctx)`, `context.AfterFunc(ctx, fn)` | Hand-rolled goroutine watchers |
| **1.21** | Sync Once Helpers | `sync.OnceFunc(fn)`, `sync.OnceValue(fn)` | `sync.Once` + external var pattern |
| **1.20** | Multi-Error Combine | `errors.Join(err1, err2)` | `fmt.Errorf("%w; %w")` / `multierr` |
| **1.20** | String Prefix / Suffix Cut | `rest, ok := strings.CutPrefix(s, prefix)` | `strings.HasPrefix` + `TrimPrefix` |
| **1.20** | Clone String/Byte | `strings.Clone(s)`, `bytes.Clone(b)` | `string([]byte(s))` / `append([]byte(nil), ...)` |
| **1.20** | Context Cancel Cause | `context.WithCancelCause(parent)` | Uninformative context cancel errors |
| **1.19** | Typed Atomic Values | `atomic.Int64`, `atomic.Pointer[T]`, `atomic.Bool` | `atomic.Value` + type assertion / pointer arithmetic |
| **1.19** | Efficient Append Format | `fmt.Appendf(buf, "format %s", val)` | `[]byte(fmt.Sprintf(...))` |
| **1.18** | `any` Built-in | `any` | `interface{}` |
| **1.18** | Generics | Generic functions and types with type constraints | `interface{}`-based duplication |
| **1.18** | Byte Cut | `bytes.Cut(b, sep)` | `bytes.IndexByte` + slicing |
| **1.17** | Build Constraints | `//go:build linux || darwin` | `// +build linux darwin` |
| **1.13** | Error Is / As | `errors.Is(err, target)`, `errors.As(err, &target)` | `err == target` / direct type assertion |
| **1.0+** | Time Measurement | `time.Since(start)`, `time.Until(deadline)` | `time.Now().Sub(start)`, `deadline.Sub(time.Now())` |

---

## Core Principles

### 1. Clear is Better than Clever

Go favors readability and simplicity over abstraction and cleverness. Code should be obvious. If a function is difficult to follow on a single read, simplify its control flow.

```go
// Idiomatic: Direct, linear control flow. Note: no "Get" prefix — Go omits it.
func LookupUser(id string) (*User, error) {
    user, err := db.FindUser(id)
    if err != nil {
        return nil, fmt.Errorf("finding user %s: %w", id, err)
    }
    return user, nil
}
```

### 2. Make the Zero Value Useful

Design types so their zero value is immediately usable without initialization. This eliminates boilerplate constructors. `sync.Mutex` and `bytes.Buffer` are the gold standard for this.

```go
// Idiomatic: Ready to use immediately
type Counter struct {
    mu    sync.Mutex
    count int
}

func (c *Counter) Inc() {
    c.mu.Lock()
    c.count++
    c.mu.Unlock()
}
```

### 3. Return Early, Keep the Happy Path Left

Handle errors and edge cases immediately and return. Do not use `else` blocks for the main logic. The "happy path" of your function should remain un-indented.

---

## Package Organization: Flat by Default

**Anti-Pattern:** Using deeply nested directory trees or relying heavily on an `internal/` folder by default to artificially enforce "Clean Architecture" layers. This leads to circular dependencies and difficult navigation.

### 1. The Single-Package Default

Start flat. For simple microservices or command-line tools, keep files in the root package (or alongside `main.go`). Only create a new package when you truly need a distinct namespace to clarify the code, or when you need to decouple a strictly independent domain.

### 2. The Proper Use of `internal/`

The `internal/` directory has a specific compiler enforcement: it prevents other modules from importing the code inside it.

- **For Applications:** If you are building an executable binary, external consumers cannot import your code anyway. Using `internal/` here merely adds unnecessary path depth.
- **For Libraries:** Use `internal/` sparingly. Reserve it for complex subsystems where you must share exported types across your own internal packages while preventing external consumers from relying on them.

```
// Flat, feature-focused library or simple app
myproject/
├── main.go           # Entry point (if application)
├── server.go         # Core logic
├── config.go         # Configuration
├── parser.go         # Domain specific parsing
├── parser_test.go
├── go.mod
└── go.sum
```

### 3. Domain Packages for Service Applications

When an application has genuinely distinct, independently testable domains, give each its own top-level package (one level deep, no layer nesting). Each package owns one concern; `main.go` wires them together.

```
// Web service with distinct domain packages
myservice/
├── main.go        # Wires everything together; no business logic
├── config/        # Config struct, env loading
├── auth/          # Identity verification, session middleware
├── db/            # Data store client + queries
├── storage/       # Blob storage (S3, R2, GCS)
├── billing/       # Payment provider + credit ledger
├── jobs/          # Job lifecycle + worker handler (same domain, one package)
├── web/           # HTTP handlers + templates + static assets
├── transcribe/    # Domain-specific processing (pure functions)
├── Makefile
├── Dockerfile
└── .env.example
```

**Rules for domain packages:**
- Each package has **one clear purpose** — name it after what it does (`jobs/`), not what layer it is (`service/`).
- Packages do not import each other sideways. Cycles indicate wrong boundaries; `main` is the wiring point.
- Related sub-concerns that travel together stay in one package (e.g. job creation and worker handling in `jobs/`).
- HTTP handlers and the templates they render belong together in `web/`.
- Avoid `utils/`, `helpers/`, or `common/` packages — they indicate unclear domain ownership.
- **Reject Clean Architecture / DDD layer packages** (`service/`, `repository/`, `controller/`, `domain/`). Layer-named packages cause circular imports and force interface proliferation in Go.

---

## Interface Design

### 1. Interfaces are Discovered, Not Designed Upfront

Write concrete types first. Only define an interface when you discover that multiple types need to be used interchangeably by a consumer.

### 2. Define Interfaces Where They Are Used

Interfaces belong in the package that *consumes* them, not the package that *implements* them. This decouples packages cleanly.

```go
// processor/processor.go

// Idiomatic: The consumer defines exactly what it needs.
type UserFetcher interface {
    FetchUser(id string) (*User, error)
}

type Processor struct {
    fetcher UserFetcher
}
```

### 3. Accept Interfaces, Return Structs

Require the smallest interface possible as an input parameter (e.g., `io.Reader` instead of `*os.File`), but return a concrete struct so callers have access to all fields and methods without type assertions.

---

## Library API Design

### Domain Object as Entry Point

When designing a Go library that wraps a stateful resource (database connection, vault, client session), make that resource struct the primary object. Its methods return domain-typed sub-objects.

**Avoid:**
- Passing a config/resource struct as the first argument to every package-level function.
- Package-level global state for library code that may be embedded.

**Idiomatic Pattern:**

```go
// Open the primary resource once
v, err := vault.Open(path)

// Domain operations are methods on the primary object
idx, err := v.People()             // returns *people.Index, error
note, err := v.Daily(time.Now())   // returns *daily.Note, error

// Sub-packages define rich domain types; callers use type inference
p, err := idx.FindOne("Steve")     // *people.Person
```

---

## Concurrency Patterns

**Anti-Pattern:** Heavy, static worker pools. Go's runtime scheduler is highly optimized; avoid hand-rolling thread-pool abstractions.

### 1. Share Memory by Communicating

Prefer passing data across channels rather than locking shared state with mutexes when orchestrating workflows. Channels orchestrate execution; mutexes serialize execution.

### 2. Bounded Concurrency with `errgroup`

Use `errgroup.WithContext` and `SetLimit` for fan-out with concurrency limits:

```go
func FetchAll(ctx context.Context, urls []string, maxConcurrent int) error {
    g, ctx := errgroup.WithContext(ctx)
    g.SetLimit(maxConcurrent)

    for _, url := range urls {
        g.Go(func() error {
            return fetch(ctx, url)
        })
    }

    return g.Wait()
}
```

### 3. Modern Concurrency Helpers

- **`sync.WaitGroup.Go` (Go 1.25):** Simplifies routine execution without manual `Add(1)`/`Done()`:
  ```go
  var wg sync.WaitGroup
  for _, url := range urls {
      wg.Go(func() { process(url) })
  }
  wg.Wait()
  ```
- **`sync/atomic` Typed Values (Go 1.19+):** Use type-safe `atomic.Int64`, `atomic.Bool`, `atomic.Pointer[T]`:
  ```go
  var count atomic.Int64
  count.Add(1)
  val := count.Load()
  ```
- **`context.WithoutCancel` (Go 1.21):** Detach cancellation while preserving trace/request context values for background work:
  ```go
  bgCtx := context.WithoutCancel(reqCtx)
  go doBackgroundWork(bgCtx)
  ```
- **Never start a goroutine without knowing how it stops.** Every goroutine must have a well-defined termination condition governed by a `context.Context` or closed channel.

---

## Configuration and Struct Design

### Functional Options for Complex Initialization

When a struct has multiple optional configuration parameters, use functional options:

```go
type Server struct {
    addr    string
    timeout time.Duration
}

type Option func(*Server)

func WithTimeout(d time.Duration) Option {
    return func(s *Server) { s.timeout = d }
}

func NewServer(addr string, opts ...Option) *Server {
    s := &Server{
        addr:    addr,
        timeout: 30 * time.Second, // Default
    }
    for _, opt := range opts {
        opt(s)
    }
    return s
}
```

---

## Error Handling

### 1. Errors are Values

Treat errors as values to be inspected and returned explicitly rather than exceptions.

### 2. Wrap for Context, Not Stack Traces

Wrap errors with context explaining what failed:

```go
data, err := os.ReadFile(path)
if err != nil {
    return fmt.Errorf("loading config file %s: %w", path, err)
}
```

### 3. Modern Error Checking and Combining

- **`errors.Is` & `errors.As` (Go 1.13+):** Always use `errors.Is(err, target)` instead of `err == target`, and `errors.As(err, &target)` instead of type assertions.
- **`errors.Join` (Go 1.20+):** Combine multiple independent errors into one:
  ```go
  return errors.Join(err1, err2, err3)
  ```
- **`errors.AsType[T]` (Go 1.26):** Type-safe error extraction without manual pointer declaration:
  ```go
  if pe, ok := errors.AsType[*os.PathError](err); ok {
      log.Println("path error at:", pe.Path)
  }
  ```

---

## Standard Library & Modern Collections

Always prefer modern standard library packages over third-party utilities or custom helper loops.

### Slices (`slices` package, Go 1.21+)

```go
import "slices"

// Search & Inspection
slices.Contains(s, needle)
slices.Index(s, needle) // -1 if not found
slices.ContainsFunc(s, func(v string) bool { return strings.HasPrefix(v, "a") })

// Sorting
slices.Sort(s)
slices.SortFunc(s, func(a, b User) int { return cmp.Compare(a.Name, b.Name) })
slices.IsSorted(s)

// Manipulation
slices.Compact(s)                  // removes consecutive duplicates
slices.Delete(s, i, j)            // removes [i, j)
slices.Clone(s)                   // shallow copy
slices.Concat(s1, s2, s3)         // combine slices (Go 1.22)
```

### Maps (`maps` package, Go 1.21+)

```go
import "maps"

maps.Clone(m)                                    // shallow copy
maps.Copy(dst, src)                             // copy src into dst
maps.DeleteFunc(m, func(k K, v V) bool { ... })  // conditional deletion
maps.Equal(m1, m2)                              // equality comparison
```

### Iterators (`iter`, `slices`, `maps`, Go 1.23+)

Expose sequences without allocating intermediate slices using `iter.Seq` and `iter.Seq2`:

```go
func (idx *Index) All() iter.Seq[*Person] {
    return func(yield func(*Person) bool) {
        for _, p := range idx.people {
            if !yield(p) {
                return
            }
        }
    }
}

// Consuming iterators
for p := range idx.All() { ... }

// Converting between iterators and slices
users := slices.Collect(idx.All())
keys  := slices.Sorted(maps.Keys(myMap))
```

### Utility Packages (`cmp`, `math/rand/v2`, `strings`)

- **`cmp.Or` (Go 1.22):** Returns the first non-zero argument:
  ```go
  cfg.Timeout = cmp.Or(cfg.Timeout, 30*time.Second)
  name = cmp.Or(os.Getenv("NAME"), "default")
  ```
- **`min` and `max` (Go 1.21):** Built-in functions for comparable types: `m := min(a, b)`.
- **`clear` (Go 1.21):** Empties maps or zeroes slice elements: `clear(m)`, `clear(s)`.
- **`math/rand/v2` (Go 1.22):** Auto-seeded, type-generic generator: `rand.IntN(100)`, `rand.N(5*time.Second)`.
- **`strings.CutPrefix` / `CutSuffix` (Go 1.20):** `if rest, ok := strings.CutPrefix(s, "prefix:"); ok { ... }`.
- **`strings.SplitSeq` / `strings.Lines` (Go 1.24):** Zero-allocation iteration over substrings/lines.

### JSON (`encoding/json` & `encoding/json/v2`)

- **`omitzero` tag (Go 1.24):** Correctly omits zero structs and `time.Time{}`:
  ```go
  type Event struct {
      Name      string    `json:"name"`
      StartedAt time.Time `json:"started_at,omitzero"`
  }
  ```
- **`encoding/json/v2` (Go 1.27):** Stricter, interoperable defaults for new projects.

---

## Generics (Go 1.18 – Go 1.27)

Generics exist to eliminate duplicated algorithms across types, not to create complex class hierarchies.

### When to Use Generics

Use generics when an algorithm operates identically across multiple concrete types:

```go
func Map[S, T any](slice []S, f func(S) T) []T {
    result := make([]T, len(slice))
    for i, v := range slice {
        result[i] = f(v)
    }
    return result
}
```

- In Go 1.27+, define generic methods directly on types (`func (s Set[T]) Map[U any](...)`).
- **Avoid:** Generic base repositories, generic service wrappers, or using `any` when a concrete type/interface is known.

---

## HTTP: Production-Grade `net/http`

### 1. Improved stdlib Router (Go 1.22+)

Standard `net/http` ServeMux handles HTTP methods and path parameters natively:

```go
mux := http.NewServeMux()

mux.HandleFunc("GET /users", listUsers)
mux.HandleFunc("POST /users", createUser)
mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) {
    id := r.PathValue("id")
    // ...
})
mux.HandleFunc("GET /files/{path...}", serveFiles)
```

### 2. Mandatory Server Timeouts

`http.ListenAndServe` has no timeouts by default. Always configure an `http.Server`:

```go
srv := &http.Server{
    Addr:              ":8080",
    Handler:           mux,
    ReadHeaderTimeout: 5 * time.Second,   // Slowloris mitigation
    ReadTimeout:       10 * time.Second,
    WriteTimeout:      30 * time.Second,
    IdleTimeout:       120 * time.Second,
}
```

### 3. Graceful Shutdown

Always implement clean shutdown to drain active connections:

```go
func run(ctx context.Context) error {
    ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
    defer stop()

    srv := &http.Server{ /* timeouts configured */ }

    errCh := make(chan error, 1)
    go func() { errCh <- srv.ListenAndServe() }()

    select {
    case err := <-errCh:
        return err
    case <-ctx.Done():
        shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
        defer cancel()
        return srv.Shutdown(shutdownCtx)
    }
}
```

### 4. Middleware Pattern

In Go, middleware is simply `func(http.Handler) http.Handler`:

```go
func withRequestLog(logger *slog.Logger, next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        start := time.Now()
        next.ServeHTTP(w, r)
        logger.Info("request", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
    })
}
```

---

## Testing Patterns

**Anti-Pattern:** Relying on heavy BDD frameworks (Ginkgo) or complex mock generators. Write test logic in plain Go.

### 1. Table-Driven Tests with `t.Run` and `t.Helper`

```go
func TestParseConfig(t *testing.T) {
    tests := []struct {
        name    string
        input   string
        wantErr bool
    }{
        {"valid config", "port=8080", false},
        {"invalid format", "port=abc", true},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            _, err := ParseConfig(tt.input)
            if (err != nil) != tt.wantErr {
                t.Fatalf("ParseConfig() error = %v, wantErr %v", err, tt.wantErr)
            }
        })
    }
}
```

### 2. Modern Test Features

- **`t.Context()` (Go 1.24+):** Automatically canceled when the test completes. Replace `context.Background()` or manual cancel functions in tests.
- **`testing/synctest` (Go 1.25):** Deterministic concurrent testing with simulated clocks. Eliminates flaky `time.Sleep` in test code:
  ```go
  func TestTimeout(t *testing.T) {
      synctest.Test(t, func(t *testing.T) {
          ctx, cancel := context.WithTimeout(t.Context(), time.Second)
          defer cancel()
          time.Sleep(2 * time.Second) // Advances instantly in synctest
          if ctx.Err() == nil {
              t.Fatal("expected timeout")
          }
      })
  }
  ```
- **`b.Loop()` in Benchmarks (Go 1.25):** Replaces `for i := 0; i < b.N; i++` with `for b.Loop()`.
- **`t.Chdir(dir)` (Go 1.24):** Changes the working directory for the duration of the test and restores it automatically.
- **Filesystem Abstraction (`afero`):** Inject `afero.Fs` and use `afero.NewMemMapFs()` in tests to eliminate disk I/O.
- **Diffing with `cmp`:** Use `github.com/google/go-cmp/cmp` for readable struct and map diffs.

---

## Structured Logging with `log/slog` (Go 1.21+)

```go
// Pass logger with context or attributes
func HandleRequest(ctx context.Context, r *Request) {
    logger := slog.With("request_id", r.ID, "user_id", r.UserID)
    logger.Info("handling request")
    process(ctx, logger, r)
}

// Group related attributes
logger.With(slog.Group("http",
    slog.String("method", r.Method),
    slog.String("path", r.URL.Path),
    slog.Int("status", status),
))

// Correct log levels
logger.Debug("cache miss", "key", key)     // High-frequency debug data
logger.Info("server started", "addr", addr) // High-level lifecycle events
logger.Warn("retrying request", "attempt", n) // Recoverable errors
logger.Error("request failed", "err", err)  // Actionable failures
```

- Never use package-level global logging beyond `main`. Pass `*slog.Logger` as an explicit dependency.
- Never log and return the same error. Log at the application boundary, return errors up the stack.

---

## Debugging Principles

**The Go toolchain (`go run`, `go build`, `go test`) is deterministic and highly reliable.**

When debugging unexpected behavior, inspect the code before assuming toolchain or build cache issues:
1. Verify the exact file and function being compiled (`go list -f '{{.GoFiles}}' .`).
2. Check for duplicate or un-updated call sites.
3. Trace execution paths with `t.Log` or `fmt.Println`.
4. Check that error return values are not ignored or shadowed.
