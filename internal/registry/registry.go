// Package registry reads cosmos/chain-registry entries and maps them to
// forklab profiles.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kevinpita/forklab/internal/snapshot"
)

// DefaultSource is the raw content base URL of the public registry.
const DefaultSource = "https://raw.githubusercontent.com/cosmos/chain-registry/master"

// Entry is the part of a chain's registry directory that a profile uses:
// chain.json and, when the chain has one, versions.json.
type Entry struct {
	// Location is the URL or file path of chain.json.
	Location string
	Chain    Chain
	Versions []Version
}

// Chain is the profile-relevant part of chain.json.
type Chain struct {
	ChainName    string   `json:"chain_name"`
	ChainType    string   `json:"chain_type"`
	ChainID      string   `json:"chain_id"`
	DaemonName   string   `json:"daemon_name"`
	Bech32Prefix string   `json:"bech32_prefix"`
	KeyAlgos     []string `json:"key_algos"`
	Staking      struct {
		StakingTokens []struct {
			Denom string `json:"denom"`
		} `json:"staking_tokens"`
	} `json:"staking"`
	Fees struct {
		FeeTokens []FeeToken `json:"fee_tokens"`
	} `json:"fees"`
	Codebase struct {
		GitRepo string `json:"git_repo"`
		Version
	} `json:"codebase"`
	Snapshots []struct {
		Provider string `json:"provider"`
		URL      string `json:"url"`
	} `json:"snapshots"`
}

type FeeToken struct {
	Denom            string   `json:"denom"`
	FixedMinGasPrice *float64 `json:"fixed_min_gas_price"`
	LowGasPrice      *float64 `json:"low_gas_price"`
	AverageGasPrice  *float64 `json:"average_gas_price"`
}

// Version is one release: the codebase block of chain.json, which has no
// Name, or an entry of versions.json, whose Name is the upgrade plan name.
type Version struct {
	Name               string `json:"name"`
	Tag                string `json:"tag"`
	RecommendedVersion string `json:"recommended_version"`
	// Binaries maps os/arch, such as linux/amd64, to a download URL.
	Binaries map[string]string `json:"binaries"`
}

var chainArg = regexp.MustCompile(`^([a-z0-9_-]+/)?[a-z0-9]+$`)

// Fetch reads the entry of chain from source, a base URL or a local checkout
// directory. chain is a registry directory such as osmosis or
// testnets/osmosistestnet; a bare name that is not a mainnet directory is
// looked up under testnets.
func Fetch(ctx context.Context, source, chain string) (Entry, error) {
	if !chainArg.MatchString(chain) {
		return Entry{}, fmt.Errorf("%q is not a registry chain such as osmosis or testnets/osmosistestnet", chain)
	}
	dirs := []string{chain}
	if !strings.Contains(chain, "/") {
		dirs = append(dirs, "testnets/"+chain)
	}
	for _, dir := range dirs {
		e := Entry{Location: locate(source, dir+"/chain.json")}
		err := read(ctx, e.Location, &e.Chain)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Entry{}, err
		}
		var versions struct {
			Versions []Version `json:"versions"`
		}
		if err := read(ctx, locate(source, dir+"/versions.json"), &versions); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Entry{}, err
		}
		e.Versions = versions.Versions
		return e, nil
	}
	return Entry{}, fmt.Errorf("chain %s is not in the registry at %s (no %s/chain.json)", chain, source, strings.Join(dirs, "/chain.json or "))
}

func locate(source, rel string) string {
	if snapshot.IsURL(source) {
		return strings.TrimSuffix(source, "/") + "/" + rel
	}
	return filepath.Join(source, filepath.FromSlash(rel))
}

// read decodes the JSON file at location into v. A missing file is
// fs.ErrNotExist for a URL as for a path.
func read(ctx context.Context, location string, v any) error {
	data, err := load(ctx, location)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", location, err)
	}
	return nil
}

func load(ctx context.Context, location string) ([]byte, error) {
	if !snapshot.IsURL(location) {
		return os.ReadFile(location)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fmt.Errorf("GET %s: %w", location, fs.ErrNotExist)
	default:
		return nil, fmt.Errorf("GET %s: %s", location, resp.Status)
	}
	const maxSize = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", location, err)
	}
	if len(data) > maxSize {
		return nil, fmt.Errorf("GET %s: exceeds 8 MiB", location)
	}
	return data, nil
}
