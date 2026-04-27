// Package rdbcli wraps the rdb-cli binary as a subprocess. The operator does
// not embed rdb-cli source code; instead, the binary is installed via APT in
// an init container and the path is passed through env RDB_PATH.
//
// All commands run with --output json so STDOUT can be parsed deterministically.
package rdbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

// DefaultBinaryPath is where the operator init container drops the rdb binary.
const DefaultBinaryPath = "/opt/rdb/rdb"

// Client invokes rdb-cli as a subprocess.
type Client struct {
	BinaryPath  string
	BearerToken string
	BaseURL     string
	Timeout     time.Duration
}

// New constructs a Client. If binaryPath is empty, DefaultBinaryPath is used.
// Timeout defaults to 60s when zero.
func New(binaryPath, bearerToken, baseURL string, timeout time.Duration) *Client {
	if binaryPath == "" {
		binaryPath = DefaultBinaryPath
	}
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	return &Client{
		BinaryPath:  binaryPath,
		BearerToken: bearerToken,
		BaseURL:     baseURL,
		Timeout:     timeout,
	}
}

// rdbResponse mirrors rdb-cli/pkg/api/types.go APIResponse / ListResponse.
type rdbResponse struct {
	Data    json.RawMessage `json:"data"`
	Message string          `json:"message"`
	Error   string          `json:"error,omitempty"`
}

// ResourceData represents the .data field of a single-resource response.
// Other fields beyond ID are kept as raw JSON for pass-through.
type ResourceData struct {
	ID    json.Number `json:"id"`
	Other map[string]json.RawMessage
}

// CreateResource calls `rdb <type> create --<field> <value> ... --output json`.
// Returns the new resource ID as a string.
func (c *Client) CreateResource(ctx context.Context, resourceType string, fields map[string]any) (string, error) {
	args := []string{resourceType, "create", "--output", "json"}
	for k, v := range fields {
		args = append(args, "--"+k, fmt.Sprintf("%v", v))
	}
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		return "", fmt.Errorf("rdb create failed: %w (stderr: %s)", err, stderr)
	}
	id, err := extractID(stdout)
	if err != nil {
		return "", fmt.Errorf("rdb create returned unparseable response: %w (stdout: %s)", err, stdout)
	}
	return id, nil
}

// DeleteResource calls `rdb <type> delete_<type> <id> --output json`. The
// rdb-cli convention is `delete_vm` for VMs and `delete_<type>` more generally
// for namespaced lifecycle ops.
func (c *Client) DeleteResource(ctx context.Context, resourceType, id, deleteAction string) error {
	if deleteAction == "" {
		deleteAction = "delete_" + resourceType
	}
	args := []string{resourceType, deleteAction, id, "--output", "json"}
	_, stderr, err := c.run(ctx, args)
	if err != nil {
		// Idempotent: 404 errors from the API surface as non-zero exit.
		// Surface stderr so the caller can decide whether to treat as success.
		if isNotFoundErr(stderr) {
			return nil
		}
		return fmt.Errorf("rdb delete failed: %w (stderr: %s)", err, stderr)
	}
	return nil
}

// FindByField runs `rdb <type> list --<field> <value> --output json` and
// returns the first matching resource ID, or empty string if no match.
// Used for pre-create idempotency / adoption.
func (c *Client) FindByField(ctx context.Context, resourceType, field, value string) (string, error) {
	args := []string{resourceType, "list", "--" + field, value, "--output", "json"}
	stdout, stderr, err := c.run(ctx, args)
	if err != nil {
		return "", fmt.Errorf("rdb list failed: %w (stderr: %s)", err, stderr)
	}
	return firstListID(stdout)
}

// run executes the rdb binary, returning stdout, stderr, and any error.
func (c *Client) run(parent context.Context, args []string) ([]byte, []byte, error) {
	ctx, cancel := context.WithTimeout(parent, c.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.BinaryPath, args...)
	cmd.Env = append(cmd.Environ(),
		"RDB_API_BEARER_TOKEN="+c.BearerToken,
	)
	if c.BaseURL != "" {
		cmd.Env = append(cmd.Env, "RDB_API_BASE_URL="+c.BaseURL)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// extractID pulls the .data.id field from a single-resource JSON response.
func extractID(stdout []byte) (string, error) {
	var resp rdbResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", err
	}
	if resp.Error != "" {
		return "", errors.New(resp.Error)
	}
	var data struct {
		ID json.Number `json:"id"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return "", fmt.Errorf("data field missing id: %w", err)
	}
	if data.ID == "" {
		return "", errors.New("data.id was empty")
	}
	// id may be numeric or string; normalize to string.
	if i, err := data.ID.Int64(); err == nil {
		return strconv.FormatInt(i, 10), nil
	}
	return data.ID.String(), nil
}

// firstListID extracts the first .data[].id from a list-resource response.
// Returns empty string if the list is empty.
func firstListID(stdout []byte) (string, error) {
	var resp rdbResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", err
	}
	if resp.Error != "" {
		return "", errors.New(resp.Error)
	}
	var items []struct {
		ID json.Number `json:"id"`
	}
	if err := json.Unmarshal(resp.Data, &items); err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", nil
	}
	if i, err := items[0].ID.Int64(); err == nil {
		return strconv.FormatInt(i, 10), nil
	}
	return items[0].ID.String(), nil
}

// isNotFoundErr peeks at stderr for HTTP 404 markers from rdb-cli.
func isNotFoundErr(stderr []byte) bool {
	s := string(stderr)
	for _, marker := range []string{"404", "not found", "Not Found"} {
		if bytes.Contains(stderr, []byte(marker)) {
			_ = s
			return true
		}
	}
	return false
}
