package lifecycle

import (
	"context"
	"strings"
	"time"

	"craftmatrix/internal/identity/audit"
	"craftmatrix/internal/platform/httpapi"
)

const (
	// commandTime is a little longer than the agent waits for an answer.
	commandTime = 40 * time.Second
	// maxCommand is what fits in one packet of RCON, in bytes.
	maxCommand = 1400
)

// cleanCommand returns a command as the agent takes it, or says why it cannot
// be sent. The schema ServerCommand has already kept it to one line.
func cleanCommand(command string) (string, error) {
	command = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(command), "/"))
	word, _, _ := strings.Cut(strings.ToLower(command), " ")
	if at := strings.LastIndex(word, ":"); at >= 0 { // such as minecraft:stop
		word = word[at+1:]
	}
	switch {
	case command == "":
		return "", httpapi.Invalid("Enter a command")
	case command[0] == '-':
		return "", httpapi.Invalid("A command cannot begin with a dash")
	case len(command) > maxCommand:
		return "", httpapi.Invalid("The command is too long")
	case word == "stop" || word == "restart":
		// The platform would take the server for crashed.
		return "", httpapi.Invalid("Use the " + strings.ToUpper(word[:1]) + word[1:] + " button of the server instead of this command")
	}
	return command, nil
}

// sendCommand runs a command on a server and returns its answer, which is nil
// for a Bedrock server. The caller writes the audit log.
func (s *Service) sendCommand(ctx context.Context, id, command string) (*string, error) {
	command, err := cleanCommand(command)
	if err != nil {
		return nil, err
	}
	i, err := getInstance(ctx, s.Pool, id)
	switch {
	case err != nil:
		return nil, err
	case i.Kind != "server":
		return nil, httpapi.Conflict("wrong_state", "A proxy takes no commands")
	case !i.HostOnline:
		return nil, errOffline
	case i.State != "running" && i.State != "unhealthy":
		return nil, httpapi.Conflict("wrong_state", "The server takes commands only while it is running")
	}
	ctx, cancel := context.WithTimeout(ctx, commandTime)
	defer cancel()
	c, err := s.client(ctx, i.HostID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Output *string `json:"output"`
	}
	err = c.Call(ctx, "POST", "/instances/"+i.ID+"/command", obj{"command": command}, &out)
	return out.Output, agentError(err)
}

// sendCommandRequest goes on if the browser leaves, because the server does as
// well, and the audit log should have the command.
func (s *Service) sendCommandRequest(q *httpapi.Request) (any, error) {
	var in struct {
		Command string `json:"command"`
	}
	if err := q.Bind(&in); err != nil {
		return nil, err
	}
	command, err := cleanCommand(in.Command)
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(q.Context())
	i, err := getInstance(ctx, s.Pool, q.ID())
	if err != nil {
		return nil, err
	}
	out, err := s.sendCommand(ctx, i.ID, command)
	outcome := audit.Succeeded
	if err != nil {
		outcome = audit.Failed // the server may still have carried it out
	}
	record := audit.By(q, outcome).On("instance", i.ID, i.Name).With("command", command).Write(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	return obj{"output": out}, record
}
