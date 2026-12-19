package mailtd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// QuickMailbox holds the credentials of a newly created mailbox.
// Save Password securely. Token is scoped to this mailbox.
type QuickMailbox struct {
	ID       string `json:"id"`
	Address  string `json:"address"`
	Token    string `json:"-"`
	Password string `json:"-"`
}

// String omits both credentials from ordinary log output.
func (m QuickMailbox) String() string { return m.Address }

const (
	initialDifficulty = 15
	maxDifficulty     = 23
	maxStepUps        = 3
)

// Quick creates a random mailbox on the default system domain. A client
// created with New("") solves proof of work locally. A personal token skips
// the proof. The client's credentials never change.
func (c *Client) Quick(ctx context.Context) (*QuickMailbox, error) {
	domains, err := c.systemDomains(ctx)
	if err != nil {
		return nil, err
	}
	var domain string
	for _, d := range domains {
		if d.Custom || (d.ProOnly && c.token == "") {
			continue
		}
		if domain == "" || d.Default {
			domain = strings.TrimSpace(d.Domain)
		}
		if d.Default {
			break
		}
	}
	if domain == "" {
		return nil, errors.New("no system domains available")
	}

	var random [10]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	password, err := quickPassword()
	if err != nil {
		return nil, err
	}
	req := CreateAccountRequest{
		Address:  hex.EncodeToString(random[:]) + "@" + strings.ToLower(domain),
		Password: password,
	}
	difficulty, challenge := initialDifficulty, ""
	seen := make(map[string]bool, maxStepUps)
	for steps := 0; ; steps++ {
		if c.token == "" {
			req.PoW, err = solveProof(ctx, req.Address, c.nowFn().Unix(), difficulty, challenge)
			if err != nil {
				return nil, err
			}
		}
		// A step-up also returns HTTP 200 with a token. It is not a mailbox session.
		var result struct {
			Account
			Status   string `json:"status"`
			Required int    `json:"required_difficulty"`
		}
		if err := c.doJSON(ctx, http.MethodPost, "/accounts", nil, req, &result); err != nil {
			return nil, err
		}
		if result.Token == "" || strings.ContainsAny(result.Token, " \r\n\t") || seen[result.Token] {
			return nil, errors.New("invalid token in mailbox creation response")
		}
		if result.Status != "retry" {
			if strings.TrimSpace(result.ID) == "" || result.Address != req.Address {
				return nil, errors.New("invalid mailbox creation response")
			}
			return &QuickMailbox{ID: result.ID, Address: result.Address, Token: result.Token, Password: req.Password}, nil
		}
		if c.token != "" || result.ID != "" || result.Address != "" ||
			result.Required <= difficulty || result.Required > maxDifficulty {
			return nil, errors.New("invalid mailbox proof challenge")
		}
		if steps >= maxStepUps {
			return nil, errors.New("mailbox proof challenge limit reached")
		}
		difficulty, challenge = result.Required, result.Token
		seen[challenge] = true
		// Even the challenge counts against the server's one-second creation window.
		if err := c.sleepFn(ctx, time.Second); err != nil {
			return nil, err
		}
	}
}

func quickPassword() (string, error) {
	const upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const lower = "abcdefghijklmnopqrstuvwxyz"
	const digits = "0123456789"
	const alphabet = upper + lower + digits
	limit := big.NewInt(int64(len(alphabet)))
	var buf [6]byte
	// Reject incomplete mixes so every valid password is equally likely.
	for {
		for i := range buf {
			n, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return "", fmt.Errorf("generate quick password: %w", err)
			}
			buf[i] = alphabet[n.Int64()]
		}
		password := string(buf[:])
		if strings.ContainsAny(password, upper) && strings.ContainsAny(password, lower) && strings.ContainsAny(password, digits) {
			return password, nil
		}
	}
}

// The server hashes the normalized address, Unix seconds and decimal nonce
// without separators. Reuse the prefix buffer for every candidate.
func solveProof(ctx context.Context, address string, timestamp int64, difficulty int, challenge string) (map[string]any, error) {
	buf := make([]byte, 0, len(address)+40)
	prefix := strconv.AppendInt(append(buf, address...), timestamp, 10)
	for n := uint64(0); ; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		candidate := strconv.AppendUint(prefix, n, 10)
		hash := sha256.Sum256(candidate)
		if bits.LeadingZeros32(binary.BigEndian.Uint32(hash[:4])) >= difficulty {
			proof := map[string]any{"t": timestamp, "n": string(candidate[len(prefix):]), "d": difficulty}
			if challenge != "" {
				proof["token"] = challenge
			}
			return proof, nil
		}
	}
}
