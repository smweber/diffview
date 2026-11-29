#!/usr/bin/env bash
# Builds a fixture jj repo for trying diffview by hand or in a browser.
#
#   testdata/mkrepo.sh <dir>     (<dir> must not exist yet, or be empty)
#
# The result is deterministic: fixed author, timestamps and change ids.
# History, oldest first (revsets in brackets):
#
#   1 [@----] Initial project skeleton        every language, binary, 2400-line file
#   2 [@---]  Add retry logic                 Elixir/Go/Python edits, 5 scattered edits in the big file
#   3 [@--]   Rework frontend; rename util    JS/TS edits, rename+edit, pure rename, delete,
#                                             binary change, mode-only change, empty file   (bookmark: main)
#   4 [@-]    Tune schema and scripts         SQL/bash/fish/TOML/Gleam edits, no-newline-at-EOF and CRLF cases
#   5 [@]     (no description)                working-copy edits: Go edit, new Python file
#
# Beside that linear run (which other tooling selects as @---::@), a side
# branch off change 3, so the change list has more than a straight line:
#
#   6 Add layered config loader               deep single-child directories   (bookmark: feature/config)
#   7 Wire config into the server (WIP)       empty change, child of 6
#   8 Merge config loader into schema work    merge of 4 and 7, adds one file
#
# Change 2 carries the tag v0.1. With jj's built-in configuration a tagged
# change and its ancestors are immutable, so changes 1 and 2 are immutable
# and plain `jj log` leaves change 1 out as "(elided revisions)" — the
# immutable history diffview folds away. (A tag, not a repo-level
# immutable_heads() alias: jj keeps per-repo config under the user's own
# config directory, and a fixture must not write there.)
set -euo pipefail

dir=${1:?usage: mkrepo.sh <dir>}
if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then
  echo "mkrepo.sh: $dir exists and is not empty" >&2
  exit 1
fi
mkdir -p "$dir"
cd "$dir"

# Isolate from the user's jj config and pin everything jj would randomise.
# The seed must differ per command or every change gets the same change id.
export JJ_CONFIG=/dev/null
export JJ_USER="Fixture Author" JJ_EMAIL="fixture@example.com"
tick=0
jj() {
  tick=$((tick + 1))
  local stamp
  stamp=$(printf '2025-01-15T10:%02d:00+00:00' "$tick")
  JJ_RANDOMNESS_SEED=$tick JJ_TIMESTAMP=$stamp JJ_OP_TIMESTAMP=$stamp command jj --quiet "$@"
}

jj git init .

# ---------------------------------------------------------------- change 1
mkdir -p src lib cmd/server tools web db scripts assets docs gen

cat > config.toml <<'EOF'
# Service configuration
[server]
host = "127.0.0.1"
port = 8080
read_timeout = "5s"
write_timeout = "10s"

[database]
url = "postgres://localhost/app"
pool_size = 10
ssl = false

[worker]
concurrency = 4
queue = "default"
retry = false

[logging]
level = "info"
format = "json"
EOF

cat > src/app.gleam <<'EOF'
import gleam/int
import gleam/io
import gleam/list
import gleam/string

pub type Order {
  Order(id: Int, customer: String, items: List(Item))
}

pub type Item {
  Item(sku: String, quantity: Int, price_cents: Int)
}

pub fn total(order: Order) -> Int {
  order.items
  |> list.map(fn(item) { item.quantity * item.price_cents })
  |> list.fold(0, fn(acc, x) { acc + x })
}

pub fn describe(order: Order) -> String {
  let count = list.length(order.items)
  "Order #"
  <> int.to_string(order.id)
  <> " for "
  <> order.customer
  <> " ("
  <> int.to_string(count)
  <> " items)"
}

pub fn main() {
  let order =
    Order(id: 1, customer: "Ada", items: [
      Item(sku: "A-100", quantity: 2, price_cents: 1250),
      Item(sku: "B-200", quantity: 1, price_cents: 899),
    ])
  io.println(describe(order))
  io.println("Total: " <> int.to_string(total(order)))
  io.println(string.repeat("-", 20))
}
EOF

cat > src/util.gleam <<'EOF'
import gleam/list
import gleam/string

/// Splits a comma separated line into trimmed fields.
pub fn fields(line: String) -> List(String) {
  line
  |> string.split(",")
  |> list.map(string.trim)
}

/// True when the string has no visible characters.
pub fn blank(s: String) -> Bool {
  string.trim(s) == ""
}

pub fn clamp(value: Int, low: Int, high: Int) -> Int {
  case value {
    v if v < low -> low
    v if v > high -> high
    v -> v
  }
}
EOF

cat > src/math.gleam <<'EOF'
pub fn square(x: Int) -> Int {
  x * x
}

pub fn cube(x: Int) -> Int {
  x * x * x
}
EOF

cat > lib/worker.ex <<'EOF'
defmodule App.Worker do
  @moduledoc """
  Pulls jobs off the queue and runs them.
  """
  use GenServer
  require Logger

  @poll_interval 1_000

  def start_link(opts) do
    GenServer.start_link(__MODULE__, opts, name: __MODULE__)
  end

  @impl true
  def init(opts) do
    state = %{queue: Keyword.get(opts, :queue, "default"), processed: 0}
    schedule_poll()
    {:ok, state}
  end

  @impl true
  def handle_info(:poll, state) do
    state =
      case App.Queue.pop(state.queue) do
        {:ok, job} ->
          run(job)
          %{state | processed: state.processed + 1}

        :empty ->
          state
      end

    schedule_poll()
    {:noreply, state}
  end

  defp run(job) do
    Logger.info("running job #{job.id}")
    apply(job.module, job.function, job.args)
  end

  defp schedule_poll do
    Process.send_after(self(), :poll, @poll_interval)
  end
end
EOF

cat > cmd/server/main.go <<'EOF'
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"
)

type health struct {
	Status string    `json:"status"`
	Time   time.Time `json:"time"`
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(health{Status: "ok", Time: time.Now()})
}

func handleOrders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"orders": []}`))
}

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.HandleFunc("/orders", handleOrders)

	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	log.Printf("listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
EOF

cat > tools/report.py <<'EOF'
"""Summarise order totals from a CSV export."""

import csv
import sys
from collections import defaultdict
from dataclasses import dataclass


@dataclass
class Row:
    customer: str
    sku: str
    quantity: int
    price_cents: int

    @property
    def total(self) -> int:
        return self.quantity * self.price_cents


def read_rows(path):
    with open(path, newline="") as f:
        for record in csv.DictReader(f):
            yield Row(
                customer=record["customer"],
                sku=record["sku"],
                quantity=int(record["quantity"]),
                price_cents=int(record["price_cents"]),
            )


def totals_by_customer(rows):
    totals = defaultdict(int)
    for row in rows:
        totals[row.customer] += row.total
    return dict(totals)


def main(argv):
    if len(argv) != 2:
        print("usage: report.py <orders.csv>", file=sys.stderr)
        return 2
    totals = totals_by_customer(read_rows(argv[1]))
    for customer, cents in sorted(totals.items()):
        print(f"{customer:20} {cents / 100:10.2f}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
EOF

cat > web/app.js <<'EOF'
// Order list page.
const API_BASE = '/api';

async function fetchOrders() {
  const res = await fetch(`${API_BASE}/orders`);
  if (!res.ok) {
    throw new Error(`request failed: ${res.status}`);
  }
  return res.json();
}

function formatCents(cents) {
  return (cents / 100).toFixed(2);
}

function renderOrder(order) {
  const li = document.createElement('li');
  li.textContent = `#${order.id} ${order.customer} — ${formatCents(order.total)}`;
  return li;
}

const HELP_TEXT = 'Orders are refreshed every thirty seconds; press R to refresh immediately, or click on an order to see its line items, shipping status, and payment history in the side panel.';

export async function init(root) {
  const list = document.createElement('ul');
  root.append(list);
  const data = await fetchOrders();
  for (const order of data.orders) {
    list.append(renderOrder(order));
  }
  root.title = HELP_TEXT;
}
EOF

cat > web/types.ts <<'EOF'
export interface Item {
  sku: string;
  quantity: number;
  priceCents: number;
}

export interface Order {
  id: number;
  customer: string;
  items: Item[];
}

export type OrderStatus = 'pending' | 'paid' | 'shipped';

export function orderTotal(order: Order): number {
  return order.items.reduce((sum, item) => sum + item.quantity * item.priceCents, 0);
}

export function isLarge(order: Order, threshold = 10_000): boolean {
  return orderTotal(order) >= threshold;
}
EOF

cat > db/schema.sql <<'EOF'
-- Core tables
CREATE TABLE customers (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL,
    email       TEXT NOT NULL UNIQUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE orders (
    id          BIGSERIAL PRIMARY KEY,
    customer_id BIGINT NOT NULL REFERENCES customers (id),
    status      TEXT NOT NULL DEFAULT 'pending',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE order_items (
    order_id    BIGINT NOT NULL REFERENCES orders (id),
    sku         TEXT NOT NULL,
    quantity    INTEGER NOT NULL CHECK (quantity > 0),
    price_cents INTEGER NOT NULL,
    PRIMARY KEY (order_id, sku)
);

CREATE INDEX orders_customer_idx ON orders (customer_id);

SELECT c.name, count(o.id) AS orders
FROM customers c
LEFT JOIN orders o ON o.customer_id = c.id
GROUP BY c.name
ORDER BY orders DESC;
EOF

cat > scripts/deploy.sh <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

APP=${APP:-orders}
TARGET=${1:-staging}

log() {
  printf '[deploy] %s\n' "$*"
}

build() {
  log "building $APP"
  go build -o "bin/$APP" ./cmd/server
}

upload() {
  local host=$1
  log "uploading to $host"
  scp "bin/$APP" "$host:/srv/$APP/$APP.new"
  ssh "$host" "mv /srv/$APP/$APP.new /srv/$APP/$APP && systemctl restart $APP"
}

build
case "$TARGET" in
  staging) upload staging.example.com ;;
  production) upload prod.example.com ;;
  *) log "unknown target: $TARGET"; exit 1 ;;
esac
log "done"
EOF

cat > scripts/env.fish <<'EOF'
# Development environment for fish users.
set -gx APP_ENV development
set -gx ADDR ":8080"
set -gx DATABASE_URL "postgres://localhost/app"

function app-run --description "Run the server with live reload"
    if not type -q watchexec
        echo "watchexec is required" >&2
        return 1
    end
    watchexec --restart -- go run ./cmd/server
end

function app-psql
    psql $DATABASE_URL $argv
end

for dir in bin scripts
    if not contains $PWD/$dir $PATH
        set -gx PATH $PWD/$dir $PATH
    end
end
EOF

cat > docs/old-notes.md <<'EOF'
# Old notes

- Remember to rotate the staging credentials.
- The report tool was a quick hack; replace it.
- Nothing here is current.
EOF

printf 'line one\nline two\nlast line without newline' > docs/eol.txt
printf 'alpha\nbeta\n' > docs/eol2.txt
printf 'first\r\nsecond\r\nthird\r\nfourth\r\n' > docs/crlf.txt
printf '\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00' > assets/logo.bin
printf '#!/bin/sh\necho "lint ok"\n' > scripts/lint.sh
printf 'placeholder\n' > scripts/old-name.txt

{
  echo "// Code generated for the fixture; a large file with small scattered edits."
  echo "package gen"
  echo
  echo "// Table maps an index to its entry."
  echo "var Table = map[int]Entry{"
  for i in $(seq 1 2400); do
    printf '\t%d: {Name: "entry-%04d", Weight: %d, Enabled: %s},\n' "$i" "$i" $((i * 7 % 101)) "$([ $((i % 3)) -eq 0 ] && echo false || echo true)"
  done
  echo "}"
  echo
  echo "// Entry is one row of Table."
  echo "type Entry struct {"
  printf '\tName    string\n\tWeight  int\n\tEnabled bool\n'
  echo "}"
} > gen/table.go

jj commit -m "Initial project skeleton

One small program per language plus fixtures for the awkward cases."

# ---------------------------------------------------------------- change 2
sed -i 's/@poll_interval 1_000/@poll_interval 1_000\n  @max_attempts 3/' lib/worker.ex
sed -i 's/          run(job)$/          run_with_retry(job, 1)/' lib/worker.ex
cat >> lib/worker.ex <<'EOF'

defmodule App.Worker.Backoff do
  @moduledoc false

  def delay(attempt) when attempt >= 1 do
    trunc(:math.pow(2, attempt) * 100)
  end
end
EOF
python3 - <<'EOF'
import re
p = 'lib/worker.ex'
s = open(p).read()
s = s.replace('''  defp run(job) do
''', '''  defp run_with_retry(job, attempt) when attempt > @max_attempts do
    Logger.error("job #{job.id} failed after #{@max_attempts} attempts")
    :error
  end

  defp run_with_retry(job, attempt) do
    run(job)
  rescue
    error ->
      Logger.warning("job #{job.id} attempt #{attempt} failed: #{inspect(error)}")
      Process.sleep(App.Worker.Backoff.delay(attempt))
      run_with_retry(job, attempt + 1)
  end

  defp run(job) do
''')
open(p, 'w').write(s)

p = 'cmd/server/main.go'
s = open(p).read()
s = s.replace('''func main() {''', '''// withRetry calls fn until it succeeds or attempts run out.
func withRetry(attempts int, fn func() error) error {
	var err error
	for i := 0; i < attempts; i++ {
		if err = fn(); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 100 * time.Millisecond)
	}
	return err
}

func main() {''')
s = s.replace('	log.Fatal(srv.ListenAndServe())', '	log.Fatal(withRetry(3, srv.ListenAndServe))')
s = s.replace('json.NewEncoder(w).Encode(health{Status: "ok", Time: time.Now()})', 'json.NewEncoder(w).Encode(health{Status: "ok", Time: time.Now().UTC()})')
open(p, 'w').write(s)

p = 'tools/report.py'
s = open(p).read()
s = s.replace('import csv\nimport sys\n', 'import csv\nimport sys\nimport time\n')
s = s.replace('''def totals_by_customer(rows):''', '''def retry(fn, attempts=3, delay=0.1):
    """Call fn until it stops raising OSError."""
    for attempt in range(1, attempts + 1):
        try:
            return fn()
        except OSError:
            if attempt == attempts:
                raise
            time.sleep(delay * attempt)


def totals_by_customer(rows):''')
s = s.replace('    totals = totals_by_customer(read_rows(argv[1]))', '    rows = retry(lambda: list(read_rows(argv[1])))\n    totals = totals_by_customer(rows)')
open(p, 'w').write(s)
EOF
# Five small edits spread across the 2400-line file.
sed -i -e 's/Name: "entry-0010", Weight: 70/Name: "entry-0010", Weight: 71/' \
       -e 's/Name: "entry-0600", Weight: [0-9]*, Enabled: false/Name: "entry-0600", Weight: 0, Enabled: true/' \
       -e '/Name: "entry-1200"/a\	// 1201 is intentionally heavier than its neighbours.' \
       -e '/Name: "entry-1800"/d' \
       -e 's/Name: "entry-2395"/Name: "entry-2395-renamed"/' gen/table.go

jj commit -m "Add retry logic to worker, server and report tool"

# ---------------------------------------------------------------- change 3
python3 - <<'EOF'
p = 'web/app.js'
s = open(p).read()
s = s.replace("const API_BASE = '/api';", "const API_BASE = '/api/v2';\nconst REFRESH_MS = 30_000;")
s = s.replace('''function formatCents(cents) {
  return (cents / 100).toFixed(2);
}''', '''function formatCents(cents, currency = 'USD') {
  return new Intl.NumberFormat('en-US', { style: 'currency', currency }).format(cents / 100);
}''')
s = s.replace("press R to refresh immediately, or click on an order", "press R to refresh right away, or select an order")
s = s.replace('''  root.title = HELP_TEXT;
''', '''  root.title = HELP_TEXT;
  setTimeout(() => init(root), REFRESH_MS);
''')
open(p, 'w').write(s)

p = 'web/types.ts'
s = open(p).read()
s = s.replace("  priceCents: number;\n}", "  priceCents: number;\n  note?: string;\n}")
s = s.replace("export type OrderStatus = 'pending' | 'paid' | 'shipped';", "export type OrderStatus = 'pending' | 'paid' | 'shipped' | 'cancelled';")
s = s.replace("  items: Item[];\n}", "  items: readonly Item[];\n  status: OrderStatus;\n}")
s = s.replace("export function isLarge(order: Order, threshold = 10_000): boolean {", "export function isLarge(order: Order, threshold: number = 25_000): boolean {")
open(p, 'w').write(s)
EOF
mv src/util.gleam src/helpers.gleam
sed -i 's|/// True when the string has no visible characters.|/// True when the string is empty or only whitespace.|' src/helpers.gleam
mv scripts/old-name.txt scripts/new-name.txt
rm docs/old-notes.md
printf '\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x02\x00\x00\x00\x02\x08\x06\x00\x00\x00\xff' > assets/logo.bin
chmod +x scripts/lint.sh
: > web/.keep

jj commit -m "Rework frontend types; rename util module

Also drops the stale notes and refreshes the logo."
jj bookmark create main -r @-

# ---------------------------------------------------------------- change 4
python3 - <<'EOF'
p = 'db/schema.sql'
s = open(p).read()
s = s.replace("    status      TEXT NOT NULL DEFAULT 'pending',", "    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'shipped', 'cancelled')),")
s = s.replace("CREATE INDEX orders_customer_idx ON orders (customer_id);", "CREATE INDEX orders_customer_idx ON orders (customer_id);\nCREATE INDEX orders_status_idx ON orders (status) WHERE status <> 'shipped';")
s = s.replace("GROUP BY c.name\nORDER BY orders DESC;", "WHERE o.status <> 'cancelled'\nGROUP BY c.name\nORDER BY orders DESC\nLIMIT 50;")
open(p, 'w').write(s)

p = 'scripts/deploy.sh'
s = open(p).read()
s = s.replace('''build
case''', '''if [[ -n "${DRY_RUN:-}" ]]; then
  log "dry run: skipping build and upload"
  exit 0
fi

build
case''')
s = s.replace('  go build -o "bin/$APP" ./cmd/server', '  CGO_ENABLED=0 go build -trimpath -o "bin/$APP" ./cmd/server')
open(p, 'w').write(s)

p = 'scripts/env.fish'
s = open(p).read()
s = s.replace('set -gx ADDR ":8080"', 'set -gx ADDR ":9090"')
s = s.replace('''function app-psql
    psql $DATABASE_URL $argv
end''', '''function app-psql --description "Open psql against the dev database"
    psql $DATABASE_URL $argv
end

function app-test
    go test ./... $argv
end''')
open(p, 'w').write(s)

p = 'config.toml'
s = open(p).read()
s = s.replace('port = 8080', 'port = 9090')
s = s.replace('retry = false', 'retry = true\nmax_attempts = 3\nbackoff = ["100ms", "200ms", "400ms"]')
s = s.replace('pool_size = 10', 'pool_size = 20')
open(p, 'w').write(s)

p = 'src/app.gleam'
s = open(p).read()
s = s.replace('''pub fn total(order: Order) -> Int {
  order.items
  |> list.map(fn(item) { item.quantity * item.price_cents })
  |> list.fold(0, fn(acc, x) { acc + x })
}''', '''pub fn line_total(item: Item) -> Int {
  item.quantity * item.price_cents
}

pub fn total(order: Order) -> Int {
  order.items
  |> list.map(line_total)
  |> int.sum
}''')
s = s.replace('  io.println("Total: " <> int.to_string(total(order)))', '  io.println("Total (cents): " <> int.to_string(total(order)))')
open(p, 'w').write(s)
EOF
# No-newline cases: one file keeps lacking it while its last line changes,
# the other loses the newline it had.
printf 'line one\nline 2\nfinal line, still without newline' > docs/eol.txt
printf 'alpha\nbeta' > docs/eol2.txt
# Line endings: line 2 only loses its CR, line 3 changes text and keeps CRLF.
printf 'first\r\nsecond\nthird line\r\nfourth\r\n' > docs/crlf.txt

jj commit -m "Tune schema and scripts"

# ---------------------------------------------------------------- change 5 (working copy)
sed -i 's|mux.HandleFunc("/orders", handleOrders)|mux.HandleFunc("/orders", handleOrders)\n\tmux.HandleFunc("/healthz", handleHealth)|' cmd/server/main.go
cat > tools/check.py <<'EOF'
"""Fails when the fixture table has disabled entries with weight."""

import re
import sys

PATTERN = re.compile(r'Weight: (\d+), Enabled: false')


def main(path="gen/table.go"):
    bad = [m.group(1) for m in PATTERN.finditer(open(path).read()) if int(m.group(1)) > 90]
    print(f"{len(bad)} heavy disabled entries")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
EOF
jj status > /dev/null

# ---------------------------------------------------------------- side branch (changes 6-8)
# Built by visiting the branch and coming back, so @ stays change 5.
wc=$(jj log --no-graph -r @ -T change_id)
tune=$(jj log --no-graph -r @- -T change_id)
jj new @-- -m "Add layered config loader"
mkdir -p pkg/config/internal/loader/testdata pkg/config/schema/v1
cat > pkg/config/internal/loader/loader.go <<'EOF'
// Package loader reads layered configuration: defaults, file, environment.
package loader

import (
	"fmt"
	"os"
	"strings"
)

// Layer is one source of settings; later layers win.
type Layer map[string]string

// Merge flattens layers into one, last writer wins.
func Merge(layers ...Layer) Layer {
	out := Layer{}
	for _, l := range layers {
		for k, v := range l {
			out[k] = v
		}
	}
	return out
}

// Env returns the settings found in the environment under prefix.
func Env(prefix string) Layer {
	out := Layer{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, prefix) {
			out[strings.ToLower(strings.TrimPrefix(k, prefix))] = v
		}
	}
	return out
}

func (l Layer) String() string {
	return fmt.Sprintf("%d settings", len(l))
}
EOF
cat > pkg/config/internal/loader/testdata/sample.toml <<'EOF'
[server]
port = 9999
EOF
cat > pkg/config/schema/v1/settings.sql <<'EOF'
CREATE TABLE settings (
    key   text PRIMARY KEY,
    value text NOT NULL
);
EOF
sed -i 's|^level = "info"|level = "debug"|' config.toml
jj bookmark create feature/config -r @
jj new -m "Wire config into the server (WIP)"
wip=$(jj log --no-graph -r @ -T change_id)
jj new "$tune" "$wip" -m "Merge config loader into schema work"
printf 'Config loading is layered: defaults, file, environment.\n' > docs/config.md
jj edit "$wc"
jj tag set v0.1 -r @---

echo "fixture repo ready: $PWD"
