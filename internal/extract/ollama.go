package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Ollama talks to a local Ollama server.
type Ollama struct {
	URL   string // e.g. http://localhost:11434
	Model string // e.g. qwen3:8b
	Think bool   // let the model reason before answering: slower, usually better judgment
}

// Available reports whether the server is up and has the model pulled.
func (o Ollama) Available(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(o.URL, "/")+"/api/tags", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("ollama isn't reachable at %s: %w", o.URL, err)
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return fmt.Errorf("ollama /api/tags: %w", err)
	}
	for _, m := range tags.Models {
		if m.Name == o.Model || m.Name == o.Model+":latest" {
			return nil
		}
	}
	return fmt.Errorf("ollama doesn't have %s (run: ollama pull %s)", o.Model, o.Model)
}

// Chat sends one system + user message and returns the reply, constrained to
// the JSON schema. With thinking on, Ollama returns the reasoning separately
// and the content is still the JSON.
func (o Ollama) Chat(ctx context.Context, system, user string, schema any) (string, error) {
	body, err := json.Marshal(map[string]any{
		"model": o.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"format":     schema,
		"stream":     false,
		"think":      o.Think,
		"keep_alive": "10m",
		"options":    map[string]any{"temperature": 0, "num_ctx": 16384},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.URL, "/")+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("ollama reply: %w", err)
	}
	return out.Message.Content, nil
}
