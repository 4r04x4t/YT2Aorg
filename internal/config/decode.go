package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// decode reads the content of config.yaml on top of cfg and refuses names that
// it does not know. A name such as data_cap.limit means its two-line form: the
// guides, the messages and the settings page write names that way, and whoever
// copies one must not end up without a server.
func decode(data []byte, cfg *Config) error {
	plain := *cfg
	err := decodeStrictly(data, &plain)
	if err == nil {
		*cfg = plain
		return nil
	}
	nested, dotted := nestDottedNames(data)
	if len(dotted) == 0 {
		return err
	}
	joined := *cfg
	nestedErr := decodeStrictly(nested, &joined)
	if nestedErr == nil {
		*cfg = joined
		return nil
	}
	return otherProblems(err, nestedErr, dotted)
}

func decodeStrictly(data []byte, cfg *Config) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// nestDottedNames writes every dotted name at the top of the file in its nested
// form. It returns the names that it changed.
func nestDottedNames(data []byte) (nested []byte, dotted []string) {
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return nil, nil
	}
	root := document.Content[0]
	pairs := root.Content
	root.Content = nil
	for at := 0; at+1 < len(pairs); at += 2 {
		name, value := pairs[at], pairs[at+1]
		if !strings.Contains(name.Value, ".") {
			root.Content = append(root.Content, name, value)
		}
	}
	for at := 0; at+1 < len(pairs); at += 2 {
		name, value := pairs[at], pairs[at+1]
		if !strings.Contains(name.Value, ".") {
			continue
		}
		dotted = append(dotted, name.Value)
		steps := strings.Split(name.Value, ".")
		section := root
		for _, step := range steps[:len(steps)-1] {
			section = subsection(section, step)
		}
		section.Content = append(section.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: steps[len(steps)-1]}, value)
	}
	nested, err := yaml.Marshal(root)
	if err != nil {
		return nil, nil
	}
	return nested, dotted
}

// subsection returns the mapping below name, and creates it if necessary.
func subsection(section *yaml.Node, name string) *yaml.Node {
	for at := 0; at+1 < len(section.Content); at += 2 {
		if below := section.Content[at+1]; section.Content[at].Value == name && below.Kind == yaml.MappingNode {
			return below
		}
	}
	below := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	section.Content = append(section.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, below)
	return below
}

// otherProblems returns what is wrong besides the dotted names. The line numbers
// of the first attempt are right; those of the second one belong to a text that
// the user never saw.
func otherProblems(first, second error, dotted []string) error {
	var problems *yaml.TypeError
	if errors.As(first, &problems) {
		others := slices.DeleteFunc(slices.Clone(problems.Errors), func(problem string) bool {
			return slices.ContainsFunc(dotted, func(name string) bool {
				return strings.Contains(problem, "field "+name+" not found")
			})
		})
		if len(others) > 0 {
			return &yaml.TypeError{Errors: others}
		}
	}
	return errors.New(regexp.MustCompile(`line \d+: `).ReplaceAllString(second.Error(), ""))
}

// expandHome replaces ~ at the beginning of the paths, as a shell does.
func (c *Config) expandHome() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	expand := func(path *string) {
		if *path == "~" || strings.HasPrefix(*path, "~/") || strings.HasPrefix(*path, `~\`) {
			*path = filepath.Join(home, (*path)[1:])
		}
	}
	for _, path := range []*string{
		&c.WorkDir, &c.Cookies, &c.RAMDisk, &c.Server.Database, &c.Telegram.TokenFile, &c.Web.TLSCert, &c.Web.TLSKey,
	} {
		expand(path)
	}
	for name, route := range c.Routes.Named {
		expand(&route.LoginFile)
		expand(&route.File)
		c.Routes.Named[name] = route
	}
}
