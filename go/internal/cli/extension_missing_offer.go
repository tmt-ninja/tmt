package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type missingExtensionOffer struct {
	prefix   string
	command  string
	accepted bool
}

type missingExtensionOfferUI struct {
	input          io.Reader
	stdout, stderr io.Writer
	terminal       clistyle.Terminal
	userHome       string
}

func (s callerSelector) mayOfferMissingExtension(ctx context.Context, interaction clistyle.Interaction, pid int, help bool) bool {
	return !flavor.Trial && !help && s.mayPromptUpgrade(ctx, interaction, pid)
}

// prepareMissingExtensionOffer presents one offer after the caller has been
// admitted. The command is display text and is never executed by this flow.
func (ui missingExtensionOfferUI) prepareMissingExtensionOffer(
	ctx context.Context, product string, original []string, target string,
	preview func(context.Context, string, string) (release.NativeExtensionPreview, error),
	resolvePrefix func() (string, error),
) (missingExtensionOffer, *output.Failure) {
	words := make([]string, len(original))
	for i, word := range original {
		if !utf8.ValidString(word) || strings.ContainsFunc(word, unicode.IsControl) {
			return missingExtensionOffer{}, missingOfficialExtension(product)
		}
		words[i] = core.CommandWord(word)
	}

	version, size := "version unknown", "size unknown"
	if target != "" {
		if metadata, err := preview(ctx, product, target); err == nil {
			version = metadata.Version
			size = clistyle.FormatBytes(metadata.ArchiveBytes)
		}
	}
	prefix, err := resolvePrefix()
	if err != nil {
		return missingExtensionOffer{}, bindingFailure("EXTENSION_INSTALL_FAILED", err.Error(), 1)
	}
	if err := ui.writeQuestion(product, version, size, prefix); err != nil {
		return missingExtensionOffer{}, missingExtensionIOFailure()
	}
	accepted, err := ui.ask()
	if err != nil {
		return missingExtensionOffer{}, missingExtensionIOFailure()
	}
	return missingExtensionOffer{prefix: prefix, command: flavor.Binary + " " + strings.Join(words, " "), accepted: accepted}, nil
}

func (ui missingExtensionOfferUI) writeQuestion(product, version, size, prefix string) error {
	decision := clistyle.MarkDecision
	_, err := fmt.Fprintf(ui.stdout, "\n  %s %s comes from the official %s extension, which is not installed.\n\n    %s %s\n    %s\n\n",
		ui.terminal.Paint(decision.Token(), decision.Symbol()),
		ui.terminal.Paint(clistyle.TokenLiteral, flavor.Binary+" "+product),
		ui.terminal.Paint(clistyle.TokenLiteral, product),
		product, version,
		ui.terminal.Paint(clistyle.TokenDim, "verified release · "+
			clistyle.Escape(clistyle.HomePath(prefix, ui.userHome))+" · "+size+" · bundled agent skills included"))
	return err
}

func (ui missingExtensionOfferUI) ask() (bool, error) {
	if _, err := io.WriteString(ui.stderr, "  Install it now? [Y/n] "); err != nil {
		return false, err
	}
	if buffer, ok := ui.stderr.(interface{ Flush() error }); ok {
		if err := buffer.Flush(); err != nil {
			return false, err
		}
	}
	accepted, err := readConsentAnswer(ui.input, true)
	if err == nil && !accepted {
		_, err = io.WriteString(ui.stderr, "  No changes made.\n")
	}
	return accepted, err
}

func missingExtensionIOFailure() *output.Failure {
	return bindingFailure("EXTENSION_IO_ERROR", "Could not present extension installation.", 1)
}
