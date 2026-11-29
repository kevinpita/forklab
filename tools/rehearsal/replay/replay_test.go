package replay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbm "github.com/cometbft/cometbft-db"
	"github.com/cometbft/cometbft/crypto/ed25519"
	cjson "github.com/cometbft/cometbft/libs/json"
	core "github.com/cometbft/cometbft/rpc/core/types"
	sm "github.com/cometbft/cometbft/state"
	"github.com/cometbft/cometbft/types"
)

func TestZeroTargetDoesNotTouchHomeOrRPC(t *testing.T) {
	home := filepath.Join(t.TempDir(), "missing")
	if err := ToHeight(context.Background(), home, "missing", "not a URL", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("home was touched: %v", err)
	}
}

func TestRejectInvalidSource(t *testing.T) {
	if err := ToHeight(context.Background(), t.TempDir(), "missing", "file:///tmp/archive", 1); err == nil {
		t.Fatal("accepted non-HTTP source")
	}
}

func TestRejectTargetWithoutSignedSuccessor(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	key := ed25519.GenPrivKey()
	state, err := sm.MakeGenesisState(&types.GenesisDoc{ChainID: "test-chain", GenesisTime: time.Now(), Validators: []types.GenesisValidator{{PubKey: key.PubKey(), Power: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := dbm.NewDB("state", dbm.GoLevelDBBackend, data)
	if err != nil {
		t.Fatal(err)
	}
	if err = sm.NewStore(db, sm.StoreOptions{}).Save(state); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	var status core.ResultStatus
	status.NodeInfo.Network = "test-chain"
	status.SyncInfo.LatestBlockHeight = 1
	status.SyncInfo.EarliestBlockHeight = 1
	result, err := cjson.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.Error(w, "unexpected", 500)
			return
		}
		_, _ = w.Write(append(append([]byte(`{"result":`), result...), '}'))
	}))
	defer server.Close()
	err = ToHeight(context.Background(), home, "missing", server.URL, 1)
	if err == nil || !strings.Contains(err.Error(), "signed successor") {
		t.Fatalf("expected missing successor error, got %v", err)
	}
}
