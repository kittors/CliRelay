// Package docsref keeps the reference tables of the documentation site
// (website/reference) in step with the code. The tests render them from the
// permission catalog, the ready-made roles and config.example.yaml and fail
// when a page is out of date; `go test ./internal/docsref -update` rewrites
// the pages.
package docsref
