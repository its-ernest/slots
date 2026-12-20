// Command slotscheck runs the slots lifetime analyzer over Go packages.
//
// Usage:
//
//	slotscheck ./...
//	slotscheck ./path/to/package
//
// It can also be used as a go vet tool:
//
//	go vet -vettool=$(which slotscheck) ./...
package main

import (
	"golang.org/x/tools/go/analysis/singlechecker"

	"github.com/its-ernest/slots/tools/slotscheck"
)

func main() {
	singlechecker.Main(slotscheck.Analyzer)
}
