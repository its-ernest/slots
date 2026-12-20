package slotscheck_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/its-ernest/slots/tools/slotscheck"
)

func TestAnalyzer(t *testing.T) {
	testdata := analysistest.TestData()
	t.Run("escape", func(t *testing.T) {
		analysistest.Run(t, testdata, slotscheck.Analyzer, "escape")
	})
	t.Run("named", func(t *testing.T) {
		analysistest.Run(t, testdata, slotscheck.Analyzer, "named")
	})
}
