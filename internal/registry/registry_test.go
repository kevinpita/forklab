package registry_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kevinpita/forklab/internal/registry"
)

// The fixtures in testdata are chain.json and versions.json of real
// registry chains, cut down to the fields a profile uses and to the newest
// versions. kava's versions.json is left out.
func fetch(t *testing.T, chain string) registry.Entry {
	t.Helper()
	e, err := registry.Fetch(t.Context(), "testdata", chain)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestFetchReadsADirectoryAndAURLAlike(t *testing.T) {
	srv := httptest.NewServer(http.FileServer(http.Dir("testdata")))
	defer srv.Close()
	for _, chain := range []string{"osmosis", "kava", "osmosistestnet", "testnets/osmosistestnet"} {
		fromDir := fetch(t, chain)
		// A trailing slash on the base URL must not change the lookup.
		fromURL, err := registry.Fetch(t.Context(), srv.URL+"/", chain)
		if err != nil {
			t.Fatalf("%s over HTTP: %v", chain, err)
		}
		if !strings.HasPrefix(fromURL.Location, srv.URL+"/") || !strings.HasSuffix(fromURL.Location, "/chain.json") {
			t.Errorf("%s location = %s", chain, fromURL.Location)
		}
		fromURL.Location = fromDir.Location
		if !reflect.DeepEqual(fromDir, fromURL) {
			t.Errorf("%s differs between directory and URL:\n%+v\n%+v", chain, fromDir, fromURL)
		}
	}
	if e := fetch(t, "osmosistestnet"); e.Chain.ChainID != "osmo-test-5" || len(e.Versions) != 3 {
		t.Errorf("testnet entry = %s with %d versions", e.Chain.ChainID, len(e.Versions))
	}
	if e := fetch(t, "kava"); e.Chain.DaemonName != "kava" || e.Versions != nil {
		t.Errorf("entry without versions.json = %+v", e)
	}
}

func TestFetchErrors(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/badjson/chain.json") {
			_, _ = w.Write([]byte("<html>"))
			return
		}
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer broken.Close()
	tests := []struct {
		name, source, chain, want string
	}{
		{"unknown chain names both lookups", "testdata", "nochain", "no nochain/chain.json or testnets/nochain/chain.json"},
		{"unknown testnet path", "testdata", "testnets/nochain", "no testnets/nochain/chain.json)"},
		{"path traversal", "testdata", "../testdata/osmosis", "is not a registry chain"},
		{"server failure is not a missing chain", broken.URL, "osmosis", "502 Bad Gateway"},
		{"invalid json names the file", broken.URL, "badjson", "/badjson/chain.json: invalid character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := registry.Fetch(t.Context(), tt.source, tt.chain)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}
