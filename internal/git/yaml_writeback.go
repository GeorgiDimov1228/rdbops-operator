package git

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// InjectRadibaseID rewrites the YAML at path so that
// `status.radibaseId: <id>` is set, while preserving comments, key order,
// and indentation of the rest of the document.
//
// If status block does not exist, it is appended.
// If status.radibaseId already has a non-empty different value, returns an
// error rather than overwriting (write-once semantics — manual override
// detection is the caller's responsibility).
func InjectRadibaseID(path, id string) error {
	if id == "" {
		return errors.New("refusing to write empty radibaseId")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return fmt.Errorf("unexpected YAML structure in %s", path)
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return fmt.Errorf("top-level YAML in %s is not a mapping", path)
	}

	statusNode := findOrCreateMapping(doc, "status")
	existing := findScalar(statusNode, "radibaseId")
	if existing != nil && existing.Value != "" && existing.Value != id {
		return fmt.Errorf("status.radibaseId already set to %q, refusing to overwrite with %q (manual override?)", existing.Value, id)
	}
	setScalar(statusNode, "radibaseId", id)

	out, err := yaml.Marshal(&root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return os.WriteFile(path, out, 0o644)
}

// ReadRadibaseID reads `status.radibaseId` from the YAML at path. Empty
// string + nil error means "not set yet."
func ReadRadibaseID(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return "", err
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return "", nil
	}
	doc := root.Content[0]
	statusNode := findMapping(doc, "status")
	if statusNode == nil {
		return "", nil
	}
	idNode := findScalar(statusNode, "radibaseId")
	if idNode == nil {
		return "", nil
	}
	return idNode.Value, nil
}

func findMapping(parent *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value == key {
			n := parent.Content[i+1]
			if n.Kind == yaml.MappingNode {
				return n
			}
			return nil
		}
	}
	return nil
}

func findOrCreateMapping(parent *yaml.Node, key string) *yaml.Node {
	if existing := findMapping(parent, key); existing != nil {
		return existing
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	valNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	parent.Content = append(parent.Content, keyNode, valNode)
	return valNode
}

func findScalar(parent *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value == key {
			return parent.Content[i+1]
		}
	}
	return nil
}

func setScalar(parent *yaml.Node, key, value string) {
	if existing := findScalar(parent, key); existing != nil {
		existing.Value = value
		existing.Tag = "!!str"
		existing.Kind = yaml.ScalarNode
		return
	}
	parent.Content = append(parent.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	)
}
