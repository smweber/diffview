#!/usr/bin/env bash
# Builds a small fixture jj repo for trying symbol navigation — text search
# and language servers — by hand or in a browser.
#
#   testdata/mklsprepo.sh <dir>     (<dir> must not exist yet, or be empty)
#
# Two projects that need no network and no dependencies:
#
#   gleam.toml, src/*.gleam     a Gleam package at the root        (gleam lsp)
#   svc/go.mod, svc/**/*.go     a Go module in a subdirectory      (gopls)
#   tools/report.py, notes.md   no language server here: text search only
#
# History, oldest first (revsets in brackets). Deterministic: fixed author,
# timestamps and change ids.
#
#   1 [@--] Add shop service and pricing      everything
#   2 [@-]  Add discounts                     edits in Go, Gleam and Python
#   3 [@]   (no description)                  one uncommitted edit: svc/main.go
#
# What to expect: with @ selected, the files on disk are the files shown,
# so gopls / gleam lsp answer. With @- selected, svc/main.go on disk is not
# the @- version (change 3 edited it), so lookups in it — and lookups whose
# answer points into it — fall back to text search, and the panel says so.
# The old side of any diff is always an older revision: text search, unless
# the file happens to be unchanged since.
#
# build/ is ignored: `gleam lsp` compiles into it.
set -euo pipefail

dir=${1:?usage: mklsprepo.sh <dir>}
if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then
  echo "mklsprepo.sh: $dir exists and is not empty" >&2
  exit 1
fi
mkdir -p "$dir"
cd "$dir"

# Isolate from the user's jj config and pin everything jj would randomise.
export JJ_CONFIG=/dev/null
export JJ_USER="Fixture Author" JJ_EMAIL="fixture@example.com"
tick=0
jj() {
  tick=$((tick + 1))
  local stamp
  stamp=$(printf '2025-02-01T09:%02d:00+00:00' "$tick")
  JJ_RANDOMNESS_SEED=$((tick + 100)) JJ_TIMESTAMP=$stamp JJ_OP_TIMESTAMP=$stamp command jj --quiet "$@"
}

jj git init .

# ---------------------------------------------------------------- change 1
mkdir -p src svc/cart tools

cat > .gitignore <<'EOF'
build/
EOF

cat > gleam.toml <<'EOF'
name = "shop"
version = "1.0.0"

[dependencies]
EOF

# What `gleam build` writes for a package without dependencies; committed
# so that the language server has nothing to add to the working copy.
cat > manifest.toml <<'EOF'
# Do not manually edit this file, it is managed by Gleam.
#
# This file locks the dependency versions used, to make your build
# deterministic and to prevent unexpected versions from being included
# in your application.
#
# You should check this file into your source control repository.

packages = [
]

[requirements]
EOF

cat > src/pricing.gleam <<'EOF'
//// Prices are whole cents.

pub const vat_percent = 20

/// The price of `quantity` items at `unit_cents` each.
pub fn line_total(quantity: Int, unit_cents: Int) -> Int {
  quantity * unit_cents
}

/// Adds value-added tax to a net amount.
pub fn with_vat(net_cents: Int) -> Int {
  net_cents + net_cents * vat_percent / 100
}
EOF

cat > src/shop.gleam <<'EOF'
import pricing

pub type Line {
  Line(sku: String, quantity: Int, unit_cents: Int)
}

pub fn line_cost(line: Line) -> Int {
  pricing.line_total(line.quantity, line.unit_cents)
}

/// "Grüße 😀" — non-ASCII text before a name on the same line.
pub fn greeting_cost(line: Line) -> #(String, Int) {
  #("Grüße 😀", pricing.with_vat(line_cost(line)))
}
EOF

cat > svc/go.mod <<'EOF'
module example.com/shop

go 1.21
EOF

cat > svc/cart/cart.go <<'EOF'
// Package cart adds up what a customer wants to buy.
package cart

// Line is one position of a cart.
type Line struct {
	SKU       string
	Quantity  int
	UnitCents int
}

// Total returns the price of all lines, in cents.
func Total(lines []Line) int {
	sum := 0
	for _, l := range lines {
		sum += lineTotal(l)
	}
	return sum
}

func lineTotal(l Line) int {
	return l.Quantity * l.UnitCents
}
EOF

cat > svc/main.go <<'EOF'
package main

import (
	"fmt"
	"strings"

	"example.com/shop/cart"
)

func main() {
	lines := []cart.Line{
		{SKU: "tea", Quantity: 2, UnitCents: 450},
		{SKU: "cup", Quantity: 1, UnitCents: 990},
	}
	fmt.Println("Grüße 😀", cart.Total(lines), strings.ToUpper("eur"))
}
EOF

cat > tools/report.py <<'EOF'
"""Prints a sales report."""
import sys


def line_total(quantity, unit_cents):
    return quantity * unit_cents


def report(rows):
    total = 0
    for quantity, unit_cents in rows:
        total += line_total(quantity, unit_cents)
    return total


if __name__ == "__main__":
    print(report([(2, 450), (1, 990)]), file=sys.stderr)
EOF

cat > notes.md <<'EOF'
# Notes

`Total` and `line_total` are mentioned here too: a text search finds these
lines, a language server does not.
EOF

jj commit -m "Add shop service and pricing"

# ---------------------------------------------------------------- change 2
cat > svc/cart/cart.go <<'EOF'
// Package cart adds up what a customer wants to buy.
package cart

// Line is one position of a cart.
type Line struct {
	SKU       string
	Quantity  int
	UnitCents int
}

// Total returns the price of all lines, in cents, less the discount.
func Total(lines []Line, discount Discount) int {
	sum := 0
	for _, l := range lines {
		sum += lineTotal(l)
	}
	return discount.Apply(sum)
}

func lineTotal(l Line) int {
	return l.Quantity * l.UnitCents
}
EOF

cat > svc/cart/discount.go <<'EOF'
package cart

// Discount takes a percentage off a total.
type Discount struct {
	Percent int
}

// Apply returns cents less the discount.
func (d Discount) Apply(cents int) int {
	return cents - cents*d.Percent/100
}
EOF

sed -i 's|cart.Total(lines)|cart.Total(lines, cart.Discount{Percent: 10})|' svc/main.go

cat >> src/pricing.gleam <<'EOF'

/// Takes `percent` off an amount.
pub fn discounted(cents: Int, percent: Int) -> Int {
  cents - cents * percent / 100
}
EOF

sed -i 's|  #("Grüße 😀", pricing.with_vat(line_cost(line)))|  #("Grüße 😀", pricing.with_vat(pricing.discounted(line_cost(line), 10)))|' src/shop.gleam

cat > tools/report.py <<'EOF'
"""Prints a sales report."""
import sys


def line_total(quantity, unit_cents):
    return quantity * unit_cents


def discounted(cents, percent):
    return cents - cents * percent // 100


def report(rows):
    total = 0
    for quantity, unit_cents in rows:
        total += line_total(quantity, unit_cents)
    return discounted(total, 10)


if __name__ == "__main__":
    print(report([(2, 450), (1, 990)]), file=sys.stderr)
EOF

jj commit -m "Add discounts"

# ---------------------------------------------------------------- change 3
# An uncommitted edit, as an agent leaves it; diffview snapshots it at start.
sed -i 's|{SKU: "cup", Quantity: 1, UnitCents: 990},|{SKU: "cup", Quantity: 1, UnitCents: 990},\n\t\t{SKU: "pot", Quantity: 1, UnitCents: 2400},|' svc/main.go
jj status > /dev/null

echo "fixture repo ready: $PWD"
