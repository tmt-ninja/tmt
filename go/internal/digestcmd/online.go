package digestcmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func discoverCore() (string, *operationError) {
	path, err := invoke.InvokingTMT()
	if err != nil {
		return "", &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	self, err := os.Executable()
	if err != nil {
		return "", &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	selectedFile, selectedErr := os.Stat(path)
	selfFile, selfErr := os.Stat(self)
	selectedPath, selectedPathErr := filepath.EvalSymlinks(path)
	selfPath, selfPathErr := filepath.EvalSymlinks(self)
	if (selectedErr == nil && selfErr == nil && os.SameFile(selectedFile, selfFile)) ||
		(selectedPathErr == nil && selfPathErr == nil && selectedPath == selfPath) {
		return "", &operationError{"CORE_UNAVAILABLE", "TMT_EXECUTABLE selects Digest itself"}
	}
	return path, nil
}

func runOnline(selected options, stdout, stderr *os.File) int {
	if selected.route == globalRoute && (selected.operands[0] == "on" || selected.operands[0] == "off") &&
		(selected.has("max-wait") || selected.has("max-count")) {
		return writeFailure(selected, stdout, stderr, operationError{"DIGEST_SETTINGS_INVALID", "--max-wait and --max-count apply to auto only"})
	}
	var span usageSpan
	if selected.route == reportRoute {
		var failure *operationError
		span, failure = selectUsageSpan(selected, time.Now())
		if failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
	}
	path, failure := discoverCore()
	if failure != nil {
		return writeFailure(selected, stdout, stderr, *failure)
	}
	if selected.route == rulesRoute {
		data, fail := newCoreClient(path).rules(context.Background(), selected)
		if fail != nil {
			return writeFailure(selected, stdout, stderr, *fail)
		}
		return writeExit(stdout, string(data)+"\n", 0)
	}
	if selected.route == globalRoute || selected.route == memberRoute {
		client := newCoreClient(path)
		var message string
		if selected.route == globalRoute {
			message, failure = client.globalSettings(context.Background(), selected, time.Now, func() bool {
				return process.StartDetached(path, []string{"digest", "tick"}, os.Environ()) == nil
			})
		} else {
			message, failure = client.memberSettings(context.Background(), selected, time.Now)
		}
		if failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
		if err := clistyle.WriteSuccess(stdout, clistyle.OutputTerminal(stdout, false, nil), message); err != nil {
			return 1
		}
		return 0
	}
	if selected.route == tickRoute {
		if !selected.has("component-lease") {
			err := process.ReplaceWithExecutable(path, []string{"tick"}, os.Environ())
			return writeFailure(selected, stdout, stderr, operationError{"CORE_UNAVAILABLE", process.NativeFileErrorText(err)})
		}
		ctx, stop := interrupt.NotifyTermination(context.Background())
		defer stop()
		client := newCoreClient(path).persistent(dialCoreSession)
		defer client.session.close()
		until, _ := strconv.ParseUint(selected.values["component-until-ms"], 10, 64)
		if failure := runManagedDigestTick(ctx, client, selected.values["component-lease"], until, stderr); failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
		return 0
	}
	if selected.route == statusRoute {
		buckets, _ := strconv.ParseUint(selected.values["max-buckets"], 10, 64)
		result, failure := newCoreClient(path).status(context.Background(), selected.values["window"], buckets, stderr)
		if failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
		return writeExit(stdout, string(result), 0)
	}
	if selected.route == decisionsRoute {
		client := newCoreClient(path)
		var result []byte
		if selected.has("report") {
			result, failure = client.decisionsReport(context.Background(), selected)
		} else {
			result, failure = client.listDecisions(context.Background(), selected.values["since"])
		}
		if failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
		return writeExit(stdout, string(result), 0)
	}
	if selected.route == reportRoute {
		form := usageOutput{csv: selected.values["csv"], json: selected.has("json")}
		if selected.has("explain-price") {
			term := clistyle.OutputTerminal(stdout, form.json, nil)
			form.explain = &term
		}
		result, failure := newCoreClient(path).usageReport(context.Background(), span, form)
		if failure != nil {
			return writeFailure(selected, stdout, stderr, *failure)
		}
		return writeExit(stdout, string(result), 0)
	}
	return writeFailure(selected, stdout, stderr, operationError{"DIGEST_INPUT_INVALID", "Unknown Digest command"})
}

func (c coreClient) verifyClock(ctx context.Context, token string, parent int) *operationError {
	data, failure := c.api(ctx, "tick.status", struct{}{})
	if failure != nil {
		return failure
	}
	var status struct {
		SchemaVersion int    `json:"schemaVersion"`
		State         string `json:"state"`
		Holder        struct {
			Token string `json:"token"`
			PID   int    `json:"pid"`
		} `json:"holder"`
	}
	if err := json.Unmarshal(data, &status); err != nil ||
		status.SchemaVersion != 1 || status.State != "running" || status.Holder.Token != token || status.Holder.PID != parent {
		return &operationError{"DIGEST_CLOCK_LOST", "The unified clock lease or native parent could not be confirmed."}
	}
	return nil
}
