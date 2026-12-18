package schema

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Network values for SandboxSpec.
const (
	// NetworkLocal lets commands connect only to this computer. It is the default.
	NetworkLocal = "local"
	// NetworkInternet lets commands connect anywhere, and look up names.
	NetworkInternet = "internet"
)

// SandboxSpec is what a profile's commands on the computer may reach beyond the sandbox's defaults. In
// urumi.yaml it is either the word off, or a map:
//
//	sandbox:
//	  network: internet
//	  read: ["~/.kube/config"]
//	  docker: true
type SandboxSpec struct {
	// Off runs the profile's commands without the sandbox, as the person.
	Off bool `yaml:"-" json:"-"`
	// Network is local (the default) or internet.
	Network string `yaml:"network,omitempty" json:"network,omitempty"`
	// Read lists files and folders outside the lab that commands may read. ~ is the person's home folder.
	Read []string `yaml:"read,omitempty" json:"read,omitempty"`
	// Docker lets commands use Docker. Docker can reach every file on the computer.
	Docker bool `yaml:"docker,omitempty" json:"docker,omitempty"`
}

type sandboxFields SandboxSpec

// UnmarshalYAML reads the word off, or a map.
func (s *SandboxSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if strings.TrimSpace(n.Value) != "off" {
			return fmt.Errorf("line %d: sandbox must be off, or a map with network, read and docker", n.Line)
		}
		*s = SandboxSpec{Off: true}
		return nil
	}
	var f sandboxFields
	if err := n.Decode(&f); err != nil {
		return err
	}
	*s = SandboxSpec(f)
	return nil
}

// MarshalYAML writes off as the word off.
func (s SandboxSpec) MarshalYAML() (any, error) {
	if s.Off {
		return "off", nil
	}
	return sandboxFields(s), nil
}

// UnmarshalJSON reads "off", or an object.
func (s *SandboxSpec) UnmarshalJSON(b []byte) error {
	var word string
	if err := json.Unmarshal(b, &word); err == nil {
		if word != "off" {
			return fmt.Errorf("sandbox must be \"off\", or an object")
		}
		*s = SandboxSpec{Off: true}
		return nil
	}
	var f sandboxFields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*s = SandboxSpec(f)
	return nil
}

// MarshalJSON writes off as "off".
func (s SandboxSpec) MarshalJSON() ([]byte, error) {
	if s.Off {
		return json.Marshal("off")
	}
	return json.Marshal(sandboxFields(s))
}

// Internet reports whether commands may connect beyond this computer.
func (s *SandboxSpec) Internet() bool {
	return s != nil && !s.Off && s.Network == NetworkInternet
}

// Extra reports whether the profile asks for more than the sandbox's defaults, or turns it off.
func (s *SandboxSpec) Extra() bool {
	return s != nil && (s.Off || s.Internet() || len(s.Read) > 0 || s.Docker)
}
