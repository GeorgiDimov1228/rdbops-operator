package git

import (
	"errors"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
)

// AuthFromSecret converts a K8s Secret data map into a transport.AuthMethod.
//
// Recognized keys, in priority order:
//
//	"ssh-privatekey":   PEM-encoded SSH private key (for git@host:repo URLs)
//	".git-credentials": single line "https://x-token-auth:TOKEN@host" (HTTPS)
//	"username"+"password" or "username"+"token": HTTPS BasicAuth fallback
//
// Returns an error if no recognized credential is found.
func AuthFromSecret(secretData map[string][]byte) (transport.AuthMethod, error) {
	if pem, ok := secretData["ssh-privatekey"]; ok && len(pem) > 0 {
		auth, err := gitssh.NewPublicKeys("git", pem, "")
		if err != nil {
			return nil, fmt.Errorf("parse ssh-privatekey: %w", err)
		}
		return auth, nil
	}
	if creds, ok := secretData[".git-credentials"]; ok && len(creds) > 0 {
		return parseGitCredentials(string(creds))
	}
	user, hasUser := secretData["username"]
	if hasUser {
		if pw, ok := secretData["password"]; ok {
			return &githttp.BasicAuth{Username: string(user), Password: string(pw)}, nil
		}
		if tk, ok := secretData["token"]; ok {
			return &githttp.BasicAuth{Username: string(user), Password: string(tk)}, nil
		}
	}
	return nil, errors.New("git credentials secret has no recognized keys (need ssh-privatekey OR .git-credentials OR username+password/token)")
}

// parseGitCredentials extracts username/password from a single ".git-credentials"
// line of the form "https://USER:TOKEN@host[/path]".
func parseGitCredentials(line string) (transport.AuthMethod, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, errors.New(".git-credentials is empty")
	}
	at := strings.LastIndex(line, "@")
	if at < 0 {
		return nil, errors.New(".git-credentials line missing '@'")
	}
	scheme := strings.Index(line, "://")
	if scheme < 0 {
		return nil, errors.New(".git-credentials line missing scheme")
	}
	userInfo := line[scheme+3 : at]
	colon := strings.Index(userInfo, ":")
	if colon < 0 {
		return &githttp.BasicAuth{Username: userInfo, Password: ""}, nil
	}
	return &githttp.BasicAuth{
		Username: userInfo[:colon],
		Password: userInfo[colon+1:],
	}, nil
}
