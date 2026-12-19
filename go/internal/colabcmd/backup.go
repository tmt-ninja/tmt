package colabcmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

const backupWarning = "This backup is as secret as your Colab data folder: whoever has it can read every page. Never sync it to cloud storage unencrypted."

func (c *command) backup(ctx context.Context, args []string) error {
	args = withoutJSON(args)
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("%w: expected backup FOLDER, a folder that does not exist yet", errInputInvalid)
	}
	report, err := serve.Backup(ctx, c.root, c.exe, c.core, args[0])
	if err != nil {
		return err
	}
	if c.json {
		return c.print(struct {
			*serve.BackupReport
			Warning string `json:"warning"`
		}{report, backupWarning})
	}
	fields := []clistyle.DetailField{
		{Label: "backup", Value: report.Folder},
		{Label: "pages", Value: strconv.Itoa(report.Pages)},
		{Label: "attachments", Value: strconv.Itoa(report.Attachments)},
		{Label: "size", Value: fmt.Sprintf("%s in %d files", storageSize(report.Bytes), report.Files)},
	}
	if report.KeyFile != "" {
		fields = append(fields, clistyle.DetailField{Label: "key file", Value: report.KeyFile})
	}
	if err = clistyle.WriteDetail(c.out, clistyle.Terminal{}, "COLAB", fields); err != nil {
		return err
	}
	if report.KeyFile != "" {
		if _, err = fmt.Fprintln(c.out, "The key file is not in the backup, and the backup needs it. Keep a copy of it in another place."); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(c.out, backupWarning+"\nBrowsers that you paired are not in it.")
	return err
}
