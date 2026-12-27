package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/google/uuid"
)

const liveControlUsage = `usage: rencrow control agents status
       rencrow control agent <actor> on|off
       rencrow control board-thread-slots <actor> 1|2
       rencrow control drain on|off [--expected-revision <revision>]
       rencrow control init-drain-offline
       rencrow control llm status
       rencrow control llm target <target> on|off
       rencrow control llm alias <alias> on|off
       rencrow control llm switch <alias> <role-profile> <model-route>
       rencrow control llm restore <alias>
       rencrow control llm rollback
Logical controls only. No OS restart, weight unload or new model download.
The offline initializer is for the first installation only, with CORE stopped,
a new private state namespace and the existing owner credential available.
Existing accepted work keeps its admission. GET status reports draining.
If an operation's outcome is unknown, inspect status; do not blindly retry.`

func liveBool(v string) (*bool, bool) {
	if v != "on" && v != "off" {
		return nil, false
	}
	b := v == "on"
	return &b, true
}

type liveCLIAction struct {
	path             string
	agent            *agentheartbeat.LiveControlCommand
	llm              *liveGatewayApply
	expectedRevision *uint64
}

func parseLiveControlCLI(args []string) (liveCLIAction, error) {
	invalid := func() (liveCLIAction, error) { return liveCLIAction{}, errors.New("invalid control command") }
	if len(args) < 1 {
		return invalid()
	}
	switch args[0] {
	case "agents":
		if len(args) == 2 && args[1] == "status" {
			return liveCLIAction{path: liveAgentControlPath}, nil
		}
	case "agent":
		if len(args) == 3 && validControlID(args[1]) {
			if b, ok := liveBool(args[2]); ok {
				return liveCLIAction{path: liveAgentControlPath, agent: &agentheartbeat.LiveControlCommand{AgentID: args[1], Enabled: b}}, nil
			}
		}
	case "board-thread-slots":
		if len(args) == 3 && validControlID(args[1]) && (args[2] == "1" || args[2] == "2") {
			n, _ := strconv.Atoi(args[2])
			return liveCLIAction{path: liveAgentControlPath, agent: &agentheartbeat.LiveControlCommand{AgentID: args[1], BoardThreadSlots: &n}}, nil
		}
	case "drain":
		if len(args) == 2 || len(args) == 4 {
			if b, ok := liveBool(args[1]); ok {
				action := liveCLIAction{path: liveAgentControlPath, agent: &agentheartbeat.LiveControlCommand{AutonomousDrain: b}}
				if len(args) == 4 {
					if args[2] != "--expected-revision" {
						return invalid()
					}
					revision, err := strconv.ParseUint(args[3], 10, 64)
					if err != nil || strconv.FormatUint(revision, 10) != args[3] {
						return invalid()
					}
					action.expectedRevision = &revision
				}
				return action, nil
			}
		}
	case "llm":
		if len(args) == 2 && args[1] == "status" {
			return liveCLIAction{path: liveLLMControlPath}, nil
		}
		var x liveGatewayAction
		if len(args) == 2 && args[1] == "rollback" {
			x.Kind = "rollback"
		} else if len(args) == 3 && args[1] == "restore" && validControlID(args[2]) {
			x = liveGatewayAction{Kind: "alias_restore", ID: args[2]}
		} else if len(args) == 4 && (args[1] == "alias" || args[1] == "target") {
			v, ok := liveBool(args[3])
			if !ok || !validControlID(args[2]) {
				return invalid()
			}
			x = liveGatewayAction{Kind: args[1] + "_enabled", ID: args[2], Enabled: v}
		} else if len(args) == 5 && args[1] == "switch" && validControlID(args[2]) && validControlID(args[3]) && validControlID(args[4]) {
			x = liveGatewayAction{Kind: "alias_switch", ID: args[2], RoleProfile: args[3], ModelRoute: args[4]}
		} else {
			return invalid()
		}
		return liveCLIAction{path: liveLLMControlPath, llm: &liveGatewayApply{Actions: []liveGatewayAction{x}}}, nil
	}
	return invalid()
}
func executeLiveControlCLI(a liveCLIAction, cfg *config.Config, token []byte, out io.Writer) error {
	if cfg == nil || !cfg.LocalAgentOps.Enabled || cfg.Server.Port < 1 || cfg.Server.Port > 65535 || len(token) == 0 {
		return errors.New("local owner runtime unavailable")
	}
	scheme := "http"
	if cfg.Server.TLS.Enabled {
		scheme = "https"
	}
	base := scheme + "://127.0.0.1:" + strconv.Itoa(cfg.Server.Port)
	c := &http.Client{Timeout: 50 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method string, body any) ([]byte, error) {
		var reader io.Reader
		if body != nil {
			b, e := json.Marshal(body)
			if e != nil {
				return nil, e
			}
			reader = bytes.NewReader(b)
		}
		req, e := http.NewRequest(method, base+a.path, reader)
		if e != nil {
			return nil, e
		}
		req.Header.Set("Authorization", "Bearer "+string(token))
		req.Header.Set("X-RenCrow-Client", liveControlClient)
		req.Header.Set("X-RenCrow-Interaction-Profile", liveControlProfile)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		r, e := c.Do(req)
		if e != nil {
			return nil, errors.New("owner control connection failed; if POST was sent inspect status before retry")
		}
		defer r.Body.Close()
		b, e := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if e != nil {
			return nil, errors.New("owner control receipt unreadable")
		}
		if r.StatusCode != 200 {
			return nil, fmt.Errorf("owner control not confirmed (HTTP %d); inspect status before retry", r.StatusCode)
		}
		return b, nil
	}
	b, e := call(http.MethodGet, nil)
	if e != nil {
		return e
	}
	if a.agent != nil {
		var v agentheartbeat.LiveControlSnapshot
		if json.Unmarshal(b, &v) != nil || !v.Available {
			return errors.New("agent owner control unavailable")
		}
		if a.expectedRevision != nil && v.Revision != *a.expectedRevision {
			return errors.New("agent owner control revision differs; inspect status before retry")
		}
		a.agent.ExpectedRevision = v.Revision
		a.agent.RequestID = uuid.NewString()
		b, e = call(http.MethodPost, a.agent)
	} else if a.llm != nil {
		var v liveGatewaySnapshot
		if json.Unmarshal(b, &v) != nil || !v.valid() {
			return errors.New("Gateway owner control unavailable")
		}
		a.llm.ExpectedRevision = v.Revision
		b, e = call(http.MethodPost, a.llm)
	}
	if e != nil {
		return e
	}
	if !json.Valid(b) {
		return errors.New("control receipt invalid")
	}
	_, e = fmt.Fprintln(out, strings.TrimSpace(string(b)))
	return e
}
func cmdLiveControl() {
	args := os.Args[2:]
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println(liveControlUsage)
		return
	}
	offlineInit := len(args) == 1 && args[0] == "init-drain-offline"
	var a liveCLIAction
	var err error
	if !offlineInit {
		a, err = parseLiveControlCLI(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, liveControlUsage)
			os.Exit(2)
		}
	}
	cfg, err := config.LoadConfig(getConfigPath())
	if err != nil {
		fmt.Fprintln(os.Stderr, "runtime configuration unavailable")
		os.Exit(1)
	}
	t, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "local owner authorization unavailable")
		os.Exit(1)
	}
	if offlineInit {
		if err = initOfflineLiveAgentDrain(cfg, t); err != nil {
			fmt.Fprintln(os.Stderr, "offline owner drain initialization refused; preserve and inspect state")
			os.Exit(1)
		}
		fmt.Println("initialized private owner state at revision 1; autonomous admission held")
		return
	}
	if err = executeLiveControlCLI(a, cfg, t, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
