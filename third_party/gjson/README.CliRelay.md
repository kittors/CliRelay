# gjson, as CliRelay builds it

This is [tidwall/gjson](https://github.com/tidwall/gjson) v1.18.0 with one
change: the loops that look for the end of a string search for it with
`bytes.IndexByte` and eight-byte words instead of reading one byte at a time.
The root `go.mod` points at it with a `replace`.

## Why

A coding conversation with screenshots is tens of megabytes, nearly all of it a
few very long base64 strings, and gjson steps over all of them each time it is
asked for something behind them. One turn of such a conversation asks dozens of
questions on its way through the relay. Upstream gjson has no option for this.

## What differs

- `scan.go`, `scan_test.go`: the helpers and their tests. New files.
- `gjson.go`: `squash`, `tostr`, `parseString`, `parseSquash` and `validstring`
  call the helpers. Nothing else is touched.
- `go.mod`: the `go` version.
- `.github` is left out.

No result differs: not a value, a `Raw`, an `Index`, nor what is accepted as
valid. `scan_test.go` holds the helpers to the byte-at-a-time loops they
replace, and gjson's own tests are kept and run with the rest
(`scripts/ci-pr.sh`).

    diff -u "$(go env GOMODCACHE)/github.com/tidwall/gjson@v1.18.0/gjson.go" gjson.go

## Keeping it up to date

A `replace` hides the version from Dependabot and from `govulncheck`, so watch
upstream releases by hand. To move to a new one, copy its files over these, apply
the change in `gjson.go` again (the diff above shows it) and run the tests here.
If upstream takes up vectorized scans, delete this directory and the `replace`.

A program that imports the packages under `sdk/` builds with whatever gjson its
own `go.mod` names, since a `replace` counts only in the main module. It gets the
same answers, more slowly.
