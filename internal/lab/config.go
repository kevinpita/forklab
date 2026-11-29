package lab

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// nodeSettings is what configure writes into one node's config files.
type nodeSettings struct {
	ports []Port
	// peers are the other nodes as id@host:port.
	peers     []string
	blockTime time.Duration
	feeDenom  string
	// ownClient points client.toml at the node's own RPC instead of the
	// default port, which is node0's. Cosmovisor needs it: it only acts on
	// an upgrade once `<bin> status --home <home>` reports the plan height.
	ownClient bool
	// host, when set, replaces the host of every listen address: a node in
	// a container listens on all interfaces so its ports can be published.
	host string
	// clientChain, with ownClient, also puts the chain ID and the test
	// keyring backend in client.toml, for someone who runs the chain binary
	// by hand in a node's container.
	clientChain string
	rehearsal   bool
}

// configure edits config.toml and app.toml in home and returns the ports it
// set. Optional ports the chain's config lacks, and listeners the chain
// ships disabled, are left out.
func configure(home string, s nodeSettings) ([]Port, error) {
	files := []string{"config.toml", "app.toml"}
	if s.ownClient {
		files = append(files, "client.toml")
	}
	docs := map[string]*tomlDoc{}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(home, "config", file))
		if err != nil {
			return nil, err
		}
		docs[file] = parseTOML(data)
	}
	var set []Port
	for _, p := range s.ports {
		doc, ok := docs[p.File]
		if !ok {
			return nil, fmt.Errorf("%s: unknown config file", p.File)
		}
		if _, _, found := doc.find(p.Key); !found && p.optional {
			continue
		}
		applied, err := doc.setPort(p.Key, s.host, p.Port)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.File, err)
		}
		if applied {
			set = append(set, p)
		}
	}
	cfg, app := docs["config.toml"], docs["app.toml"]
	edits := []struct {
		file string
		err  error
	}{
		{"config.toml", cfg.setString("p2p.persistent_peers", strings.Join(s.peers, ","))},
		{"config.toml", cfg.set("p2p.allow_duplicate_ip", "true")},
		{"config.toml", cfg.set("p2p.addr_book_strict", "false")},
		{"config.toml", cfg.setString("consensus.timeout_commit", s.blockTime.String())},
		{"app.toml", app.set("api.enable", "true")},
		{"app.toml", app.setString("minimum-gas-prices", "0"+s.feeDenom)},
	}
	if s.rehearsal {
		if err := errors.Join(cfg.setString("p2p.seeds", ""), cfg.set("p2p.pex", "false")); err != nil {
			return nil, fmt.Errorf("config.toml: %w", err)
		}
	}
	if client, ok := docs["client.toml"]; ok {
		if err := client.setString("node", fmt.Sprintf("tcp://localhost:%d", portIn(s.ports, "rpc.laddr"))); err != nil {
			return nil, fmt.Errorf("client.toml: %w", err)
		}
		if s.clientChain != "" {
			if err := errors.Join(client.setString("chain-id", s.clientChain), client.setString("keyring-backend", "test")); err != nil {
				return nil, fmt.Errorf("client.toml: %w", err)
			}
		}
	}
	for _, e := range edits {
		if e.err != nil {
			return nil, fmt.Errorf("%s: %w", e.file, e.err)
		}
	}
	for file, doc := range docs {
		if err := os.WriteFile(filepath.Join(home, "config", file), doc.bytes(), 0o644); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// nodeID derives the CometBFT node ID from config/node_key.json: the hex of
// the first 20 bytes of sha256 over the ed25519 public key.
func nodeID(home string) (string, error) {
	path := filepath.Join(home, "config", "node_key.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var key struct {
		PrivKey struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"priv_key"`
	}
	if err := json.Unmarshal(data, &key); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	priv, err := base64.StdEncoding.DecodeString(key.PrivKey.Value)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("%s: %s is not an ed25519 private key", path, key.PrivKey.Type)
	}
	sum := sha256.Sum256(ed25519.PrivateKey(priv).Public().(ed25519.PublicKey))
	return hex.EncodeToString(sum[:20]), nil
}

// ConsensusKey is a node's CometBFT validator key, from
// config/priv_validator_key.json. PubKey is base64, as CometBFT reports it.
type ConsensusKey struct {
	Address string
	PubKey  string
}

func ReadConsensusKey(home string) (ConsensusKey, error) {
	path := filepath.Join(home, "config", "priv_validator_key.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ConsensusKey{}, err
	}
	var key struct {
		Address string `json:"address"`
		PubKey  struct {
			Value string `json:"value"`
		} `json:"pub_key"`
	}
	if err := json.Unmarshal(data, &key); err != nil {
		return ConsensusKey{}, fmt.Errorf("%s: %w", path, err)
	}
	if key.Address == "" || key.PubKey.Value == "" {
		return ConsensusKey{}, fmt.Errorf("%s: no address or pub_key", path)
	}
	return ConsensusKey{Address: strings.ToUpper(key.Address), PubKey: key.PubKey.Value}, nil
}
