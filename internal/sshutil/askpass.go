package sshutil

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"vpsm/internal/model"
)

const (
	askpassModeEnv  = "VPSM_SSH_ASKPASS"
	askpassAddrEnv  = "VPSM_SSH_ASKPASS_ADDR"
	askpassTokenEnv = "VPSM_SSH_ASKPASS_TOKEN"

	askpassTokenBytes      = 32
	askpassIOTimeout       = 5 * time.Second
	maxAskpassMessageBytes = 64 * 1024
)

type askpassRequest struct {
	Token string   `json:"token"`
	Args  []string `json:"args"`
}

type askpassResponse struct {
	Allowed bool   `json:"allowed"`
	Secret  string `json:"secret,omitempty"`
	Error   string `json:"error,omitempty"`
}

type askpassPromptKind int

const (
	promptRejected askpassPromptKind = iota
	promptPassphrase
	promptPassword
)

type askpassTarget struct {
	hosts []string
	user  string
}

type askpassBroker struct {
	listener net.Listener
	target   askpassTarget

	mu         sync.Mutex
	token      []byte
	password   []byte
	passphrase []byte
	closed     bool
}

// IsAskpassMode reports whether ssh invoked the current process as its
// SSH_ASKPASS helper.
func IsAskpassMode() bool {
	return os.Getenv(askpassModeEnv) == "1"
}

// RunAskpass sends the ssh prompt in args to the parent vpsm askpass broker,
// writes the returned secret followed by a newline on approval, and returns a
// non-nil error without writing to stdout on rejection or failure.
func RunAskpass(args []string, stdout io.Writer) error {
	addr := strings.TrimSpace(os.Getenv(askpassAddrEnv))
	token := strings.TrimSpace(os.Getenv(askpassTokenEnv))
	if addr == "" || token == "" {
		return errors.New("askpass broker configuration is missing")
	}

	conn, err := net.DialTimeout("tcp", addr, askpassIOTimeout)
	if err != nil {
		return fmt.Errorf("connect to askpass broker: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	if err := conn.SetDeadline(time.Now().Add(askpassIOTimeout)); err != nil {
		return fmt.Errorf("set askpass connection deadline: %w", err)
	}

	if err := json.NewEncoder(conn).Encode(askpassRequest{
		Token: token,
		Args:  args,
	}); err != nil {
		return fmt.Errorf("send askpass request: %w", err)
	}

	var resp askpassResponse
	if err := json.NewDecoder(io.LimitReader(conn, maxAskpassMessageBytes)).Decode(&resp); err != nil {
		return fmt.Errorf("read askpass response: %w", err)
	}
	if !resp.Allowed {
		if resp.Error != "" {
			return fmt.Errorf("askpass rejected: %s", resp.Error)
		}
		return errors.New("askpass rejected")
	}

	_, err = io.WriteString(stdout, resp.Secret+"\n")
	return err
}

func startAskpassBroker(host model.Host, creds AuthCredentials) (*askpassBroker, string, string, error) {
	rawToken := make([]byte, askpassTokenBytes)
	if _, err := rand.Read(rawToken); err != nil {
		return nil, "", "", fmt.Errorf("generate askpass token: %w", err)
	}
	tokenHex := hex.EncodeToString(rawToken)
	clear(rawToken)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", "", fmt.Errorf("start askpass broker: %w", err)
	}

	var passwordBytes []byte
	if strings.TrimSpace(creds.Password) != "" {
		passwordBytes = []byte(creds.Password)
	}
	var passphraseBytes []byte
	if strings.TrimSpace(creds.Passphrase) != "" {
		passphraseBytes = []byte(creds.Passphrase)
	}

	broker := &askpassBroker{
		listener:   listener,
		target:     newAskpassTarget(host),
		token:      []byte(tokenHex),
		password:   passwordBytes,
		passphrase: passphraseBytes,
	}

	go broker.serve()
	return broker, listener.Addr().String(), tokenHex, nil
}

func (b *askpassBroker) serve() {
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		go b.handleConn(conn)
	}
}

func (b *askpassBroker) handleConn(conn net.Conn) {
	defer func() {
		_ = conn.Close()
	}()

	_ = conn.SetDeadline(time.Now().Add(askpassIOTimeout))

	var req askpassRequest
	if err := json.NewDecoder(io.LimitReader(conn, maxAskpassMessageBytes)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(askpassResponse{
			Allowed: false,
			Error:   "invalid askpass request",
		})
		return
	}

	secret, allowed, closeAfter, errMsg := b.dispense(req.Token, req.Args)
	_ = json.NewEncoder(conn).Encode(askpassResponse{
		Allowed: allowed,
		Secret:  secret,
		Error:   errMsg,
	})
	if closeAfter {
		b.Close()
	}
}

func (b *askpassBroker) dispense(token string, args []string) (secret string, allowed, closeAfter bool, errMsg string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return "", false, false, "broker closed"
	}
	if len(b.token) == 0 || subtle.ConstantTimeCompare([]byte(token), b.token) != 1 {
		return "", false, false, "invalid token"
	}

	switch classifyAskpassPrompt(args, b.target) {
	case promptPassphrase:
		if len(b.passphrase) == 0 {
			return "", false, false, "passphrase unavailable"
		}
		secret = string(b.passphrase)
		clear(b.passphrase)
		b.passphrase = nil
		return secret, true, len(b.password) == 0, ""
	case promptPassword:
		if len(b.password) == 0 {
			return "", false, false, "password unavailable"
		}
		secret = string(b.password)
		clear(b.password)
		b.password = nil
		return secret, true, len(b.passphrase) == 0, ""
	default:
		return "", false, false, "prompt rejected"
	}
}

func (b *askpassBroker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	clear(b.password)
	b.password = nil
	clear(b.passphrase)
	b.passphrase = nil
	clear(b.token)
	b.token = nil
	listener := b.listener
	b.mu.Unlock()

	if listener != nil {
		_ = listener.Close()
	}
}

func newAskpassTarget(host model.Host) askpassTarget {
	var hosts []string
	addHost := func(raw string) {
		normalized := normalizePromptHost(raw)
		if normalized == "" {
			return
		}
		for _, existing := range hosts {
			if strings.EqualFold(existing, normalized) {
				return
			}
		}
		hosts = append(hosts, normalized)
	}

	addHost(host.HostName)
	addHost(host.Alias)

	return askpassTarget{
		hosts: hosts,
		user:  strings.TrimSpace(host.User),
	}
}

func classifyAskpassPrompt(args []string, target askpassTarget) askpassPromptKind {
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if prompt == "" {
		return promptRejected
	}

	lower := strings.ToLower(prompt)
	if isConfirmationOrHostKeyPrompt(lower) {
		return promptRejected
	}

	if strings.Contains(lower, "passphrase") {
		return promptPassphrase
	}

	if !strings.Contains(lower, "password") {
		return promptRejected
	}

	promptUser, promptHost, ok := extractPasswordPromptTarget(prompt, lower)
	if !ok {
		return promptRejected
	}

	if !target.matches(promptUser, promptHost) {
		return promptRejected
	}

	return promptPassword
}

func isConfirmationOrHostKeyPrompt(lowerPrompt string) bool {
	return strings.Contains(lowerPrompt, "authenticity of host") ||
		strings.Contains(lowerPrompt, "continue connecting") ||
		strings.Contains(lowerPrompt, "(yes/no") ||
		strings.Contains(lowerPrompt, "fingerprint") ||
		strings.Contains(lowerPrompt, "host key")
}

func extractPasswordPromptTarget(prompt, lower string) (user, host string, ok bool) {
	var candidate string

	switch {
	case strings.Contains(lower, "'s password"):
		idx := strings.Index(lower, "'s password")
		candidate = strings.TrimSpace(prompt[:idx])
	case strings.HasPrefix(prompt, "("):
		closeIdx := strings.Index(prompt, ")")
		passIdx := strings.Index(lower, "password")
		if closeIdx > 1 && closeIdx < passIdx {
			candidate = strings.TrimSpace(prompt[1:closeIdx])
		}
	case strings.Contains(lower, "password for "):
		idx := strings.Index(lower, "password for ")
		rest := strings.TrimSpace(prompt[idx+len("password for "):])
		candidate = strings.TrimSpace(strings.TrimSuffix(rest, ":"))
	}

	if candidate == "" || strings.ContainsAny(candidate, " \t\r\n") {
		return "", "", false
	}

	if at := strings.LastIndex(candidate, "@"); at >= 0 {
		user = candidate[:at]
		host = normalizePromptHost(candidate[at+1:])
	} else {
		host = normalizePromptHost(candidate)
	}

	if host == "" {
		return "", "", false
	}

	return user, host, true
}

func normalizePromptHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && len(host) > 2 {
		host = host[1 : len(host)-1]
	}
	return host
}

func (t askpassTarget) matches(promptUser, promptHost string) bool {
	hostMatched := false
	for _, expected := range t.hosts {
		if strings.EqualFold(promptHost, expected) {
			hostMatched = true
			break
		}
	}
	if !hostMatched {
		return false
	}

	if t.user != "" && promptUser != "" && promptUser != t.user {
		return false
	}

	return true
}
