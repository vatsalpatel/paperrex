package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

const askTimeout = time.Minute

// Ask runs Claude without tools, customizations or a saved conversation, so the
// text it's shown can't make it do anything.
func (Adapter) Ask(ctx context.Context, prompt, schema string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--output-format", "json", "--json-schema", schema,
		"--tools", "", "--no-session-persistence", "--strict-mcp-config", "--safe-mode")
	cmd.Dir = os.TempDir()
	cmd.Stdin = strings.NewReader(prompt)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("claude took too long")
	}
	var answer struct {
		IsError bool            `json:"is_error"`
		Result  string          `json:"result"`
		Output  json.RawMessage `json:"structured_output"`
	}
	parseErr := json.Unmarshal(out, &answer)
	switch {
	case parseErr == nil && answer.IsError:
		return nil, errors.New("claude: " + answer.Result)
	case err != nil:
		return nil, errors.New("claude: " + strings.TrimSpace(err.Error()+" "+stderr.String()))
	case parseErr != nil:
		return nil, errors.New("claude: " + parseErr.Error())
	case len(answer.Output) == 0:
		return nil, errors.New("claude gave no structured answer")
	}
	return answer.Output, nil
}
