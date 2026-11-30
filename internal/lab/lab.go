// Package lab builds and reads labs: a directory of node homes, a shared
// test keyring, a supervisor nodes.json, and lab.yaml describing it all.
//
//	<labs>/<name>/
//	    lab.yaml
//	    nodes.json
//	    keys/            test keyring and mnemonics.json
//	    node0..N-1/      node home, node.log, node.pid
//	    checkpoints/     saved chain states, see checkpoint.go
package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kevinpita/forklab/internal/profile"
	"github.com/kevinpita/forklab/internal/supervisor"
	"go.yaml.in/yaml/v3"
)

// ErrNotFound means no lab directory has the name.
var ErrNotFound = errors.New("lab not found")

type Mode string

const (
	ModeFresh Mode = "fresh"
	ModeFork  Mode = "fork"
)

// Config is lab.yaml. Profile is a copy of the profile the lab was created
// with, so later edits to the profile do not change an existing lab.
// Version is the version the lab was created with and replays from; each
// Node's Version is what it runs now.
type Config struct {
	Name       string           `yaml:"name" json:"name"`
	Mode       Mode             `yaml:"mode" json:"mode"`
	ChainID    string           `yaml:"chain_id" json:"chain_id"`
	Version    string           `yaml:"version" json:"version"`
	Validators int              `yaml:"validators" json:"validators"`
	CreatedAt  time.Time        `yaml:"created_at" json:"created_at"`
	Profile    profile.Document `yaml:"profile" json:"profile"`
	Fork       *Fork            `yaml:"fork,omitempty" json:"fork,omitempty"`
	Cosmovisor *Cosmovisor      `yaml:"cosmovisor,omitempty" json:"cosmovisor,omitempty"`
	// Runtime is RuntimeDocker when the nodes run in containers of Image,
	// and empty when they are host processes.
	Runtime string `yaml:"runtime,omitempty" json:"runtime,omitempty"`
	Image   string `yaml:"image,omitempty" json:"image,omitempty"`
	// PortOffset is what lab create moved every port up by, so that labs
	// on one host do not share ports. A lab from before the offset existed
	// has none and the default ports. Each Node's Ports are what the lab
	// listens on.
	PortOffset int       `yaml:"port_offset,omitempty" json:"port_offset"`
	Nodes      []Node    `yaml:"nodes" json:"nodes"`
	Accounts   []Account `yaml:"accounts" json:"accounts"`
}

// The runtimes a lab's nodes can run on.
const (
	RuntimeHost   = "host"
	RuntimeDocker = "docker"
)

// Cosmovisor records that the lab's nodes run under cosmovisor, which then
// switches binaries at an upgrade.
type Cosmovisor struct {
	// Path is the cosmovisor binary.
	Path string `yaml:"path" json:"path"`
	// Download makes cosmovisor fetch an upgrade binary from the links in
	// the plan info; forklab then places none.
	Download bool `yaml:"download,omitempty" json:"download,omitempty"`
}

// Fork records the chain state a fork lab started from.
type Fork struct {
	// Source is the --fork argument: a profile snapshot name, a URL, or a file.
	Source string `yaml:"source" json:"source"`
	// Archive is the cached snapshot archive.
	Archive string `yaml:"archive" json:"archive"`
	// Height is the exported block height, which the lab continues from.
	// For a fork in place it is the height the lab was created at.
	Height int64 `yaml:"height" json:"height"`
	// Method is ForkInPlace for a fork without a genesis export, and
	// empty for the export method.
	Method    string    `yaml:"method,omitempty" json:"method,omitempty"`
	AppHash   string    `yaml:"app_hash,omitempty" json:"app_hash,omitempty"`
	FirstTime time.Time `yaml:"first_time,omitempty" json:"first_time,omitzero"`
	ClockRate int       `yaml:"clock_rate,omitempty" json:"clock_rate,omitempty"`
}

// Node is one validator node. Its home is <lab>/<Name>.
type Node struct {
	Index int    `yaml:"index" json:"index"`
	Name  string `yaml:"name" json:"name"`
	// Version is the profile binary version the node runs.
	Version string `yaml:"version" json:"version"`
	NodeID  string `yaml:"node_id" json:"node_id"`
	// Validator is the key name of the node's operator account in fresh
	// mode. A fork node took over a mainnet validator whose operator key is
	// not ours, so it has Operator (the valoper address) instead.
	Validator string `yaml:"validator,omitempty" json:"validator,omitempty"`
	Operator  string `yaml:"operator,omitempty" json:"operator,omitempty"`
	Ports     []Port `yaml:"ports" json:"ports"`
}

// Port is a listen address the node owns: Key in the config File, such as
// rpc.laddr in config.toml.
type Port struct {
	File string `yaml:"file" json:"file"`
	Key  string `yaml:"key" json:"key"`
	Port int    `yaml:"port" json:"port"`
	// optional ports are set only when the chain's config file has the key.
	optional bool
}

// Account is a key in the lab keyring.
type Account struct {
	Name    string `yaml:"name" json:"name"`
	Address string `yaml:"address" json:"address"`
}

// Mnemonic is one entry of keys/mnemonics.json.
type Mnemonic struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Mnemonic string `json:"mnemonic"`
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func checkName(kind, name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%q is not a valid %s name (lowercase letters, digits, - and _)", name, kind)
	}
	return nil
}

// CheckName rejects names that are not one lowercase path segment.
func CheckName(name string) error { return checkName("lab", name) }

// Labs is the directory holding every lab, normally $FORKLAB_HOME/labs.
type Labs struct {
	Dir string
}

// Path is the directory of the lab named name, whether or not it exists.
func (l Labs) Path(name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	return filepath.Join(l.Dir, name), nil
}

const configFile = "lab.yaml"

func KeysDir(dir string) string          { return filepath.Join(dir, "keys") }
func MnemonicsPath(dir string) string    { return filepath.Join(KeysDir(dir), "mnemonics.json") }
func NodeHome(dir string, n Node) string { return filepath.Join(dir, n.Name) }
func nodeName(i int) string              { return fmt.Sprintf("node%d", i) }

func portIn(ports []Port, key string) int {
	for _, p := range ports {
		if p.Key == key {
			return p.Port
		}
	}
	return 0
}

// RPCPort is the node's CometBFT RPC port.
func (n Node) RPCPort() int { return portIn(n.Ports, "rpc.laddr") }

// Get loads the lab named name.
func (l Labs) Get(name string) (Config, string, error) {
	dir, err := l.Path(name)
	if err != nil {
		return Config{}, "", err
	}
	c, err := Load(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, "", fmt.Errorf("lab %s: %w", name, ErrNotFound)
	}
	return c, dir, err
}

// Load reads <dir>/lab.yaml. Unknown fields are errors.
func Load(dir string) (Config, error) {
	path := filepath.Join(dir, configFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	if len(c.Nodes) != c.Validators {
		return Config{}, fmt.Errorf("%s: %d validators but %d nodes", path, c.Validators, len(c.Nodes))
	}
	return c, nil
}

// Save writes <dir>/lab.yaml atomically, so a command reading the lab
// never sees a half-written file while the supervisor records a version.
func Save(dir string, c Config) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, configFile)
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// Listing is one row of List. Error is set when lab.yaml cannot be read.
type Listing struct {
	Name   string  `json:"name"`
	Dir    string  `json:"dir"`
	Config *Config `json:"config,omitempty"`
	Error  string  `json:"error,omitempty"`
}

// List returns every lab sorted by name, skipping directories being built.
func (l Labs) List() ([]Listing, error) {
	entries, err := os.ReadDir(l.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Listing
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), partialSuffix) || CheckName(e.Name()) != nil {
			continue
		}
		row := Listing{Name: e.Name(), Dir: filepath.Join(l.Dir, e.Name())}
		if c, err := Load(row.Dir); err != nil {
			row.Error = err.Error()
		} else {
			row.Config = &c
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b Listing) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// ErrRunning means the lab's supervisor answers or one of its nodes runs.
var ErrRunning = errors.New("lab is running")

// Delete removes the lab named name and returns its directory. A lab whose
// supervisor answers, or whose nodes outlived a killed supervisor, is
// refused. Containers and the network a docker lab left behind go first,
// and the lab stays when the engine does not confirm that they are gone.
// A broken lab.yaml does not stop it.
func (l Labs) Delete(name string) (string, error) {
	dir, err := l.Path(name)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("lab %s: %w", name, ErrNotFound)
	} else if err != nil {
		return "", err
	}
	if _, err := supervisor.Dial(dir); err == nil {
		return "", fmt.Errorf("lab %s: %w", name, ErrRunning)
	}
	live, err := supervisor.LiveNodes(dir)
	if errors.Is(err, fs.ErrNotExist) {
		// Without nodes.json nothing names the lab's containers. A docker
		// lab is then deleted only when the engine holds nothing of it.
		if c, loadErr := Load(dir); loadErr == nil && c.Runtime == RuntimeDocker {
			left, err := supervisor.Labelled(context.Background(), dir)
			if err != nil {
				return "", fmt.Errorf("lab %s: %w", name, err)
			}
			if len(left) > 0 {
				return "", fmt.Errorf("lab %s: its nodes.json is missing and the engine still has %s of it; remove them with docker rm -f and docker network rm, then delete the lab", name, strings.Join(left, ", "))
			}
		}
	} else if err != nil {
		return "", fmt.Errorf("lab %s: %w", name, err)
	}
	if len(live) > 0 {
		return "", fmt.Errorf("lab %s: %w (nodes %v have no supervisor)", name, ErrRunning, live)
	}
	if err := supervisor.Teardown(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("lab %s: %w", name, err)
	}
	return dir, os.RemoveAll(dir)
}
