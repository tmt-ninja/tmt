package digestcmd

import (
	"strconv"
	"strings"
)

const usageCSVHeader = "id,name,retired,line,model,input,output,cached,coveredMs,windowMs,startsAtMs,complete,unavailable,cause\n"
const creditsCSVHeader = "fromMs,toMs,balance,observedAtMs,hasCredits,unlimited,serviceTiers\n"
const exchangeCSVHeader = "senderId,sender,recipientId,recipient,kind,count,bytes\n"

func usageCSV(document usageDocument, mode string) ([]byte, *operationError) {
	var result strings.Builder
	switch mode {
	case "usage":
		result.WriteString(usageCSVHeader)
		for _, seat := range document.Usage.Seats {
			if seat.ByModel == nil {
				usageCSVSeatRow(&result, seat, usageUnattributed, "", seat.Totals)
				continue
			}
			if len(seat.ByModel) == 0 {
				usageCSVSeatRow(&result, seat, "", "", seat.Totals)
			}
			for _, model := range seat.ByModel {
				usageCSVSeatRow(&result, seat, usageLine(model.ID), model.ID, model.UsageTokens)
			}
			if seat.Unattributed != nil {
				usageCSVSeatRow(&result, seat, usageUnattributed, "", *seat.Unattributed)
			}
		}
		for _, seat := range document.Usage.Unavailable {
			cells := make([]string, 14)
			cells[0], cells[1], cells[2] = csvText(seat.ID), csvOptional(seat.Name), strconv.FormatBool(seat.Retired)
			cells[12], cells[13] = csvText(seat.Reason), csvText(seat.Cause)
			appendCSVRow(&result, cells...)
		}
		cells := make([]string, 14)
		cells[1], cells[12] = csvText(document.Usage.Other.Name), csvText(document.Usage.Other.Reason)
		appendCSVRow(&result, cells...)
	case "credits":
		result.WriteString(creditsCSVHeader)
		if document.Credits != nil {
			for _, point := range document.Credits.Points {
				appendCSVRow(&result, csvNumber(point.From), csvNumber(point.To), csvText(point.Balance), csvNumber(point.At),
					strconv.FormatBool(point.HasCredits), strconv.FormatBool(point.Unlimited), csvText(strings.Join(point.Tiers, " ")))
			}
		}
	case "exchange":
		if document.Exchange == nil {
			reason := "Core returned no exchange flow"
			for _, warning := range document.Warnings {
				if warning.Section == "exchange" {
					reason = warning.Message
					break
				}
			}
			return nil, &operationError{"EXCHANGE_UNAVAILABLE", reason}
		}
		result.WriteString(exchangeCSVHeader)
		for _, row := range document.Exchange.Pairs {
			appendCSVRow(&result, csvOptional(row.Sender.ID), csvOptional(row.Sender.Name),
				csvOptional(row.Recipient.ID), csvOptional(row.Recipient.Name), csvText(row.Kind), csvNumber(row.Count), csvNumber(row.Bytes))
		}
	}
	return []byte(result.String()), nil
}

func usageCSVSeatRow(result *strings.Builder, seat usageSeatReport, line, model string, tokens UsageTokens) {
	coverage := seat.Coverage
	appendCSVRow(result, csvText(seat.ID), csvOptional(seat.Name), strconv.FormatBool(seat.Retired), csvText(line), csvText(model),
		csvNumber(tokens.Input), csvNumber(tokens.Output), csvNumber(tokens.Cached), csvNumber(coverage.Covered), csvNumber(coverage.Window),
		csvNumber(coverage.Starts), strconv.FormatBool(coverage.Complete), "", "")
}

func appendCSVRow(out *strings.Builder, cells ...string) {
	out.WriteString(strings.Join(cells, ","))
	out.WriteByte('\n')
}

func csvNumber(n uint64) string {
	return strconv.FormatUint(n, 10)
}

func csvOptional(text *string) string {
	if text == nil {
		return ""
	}
	return csvText(*text)
}

// CSV output quotes text cells after fencing leading spreadsheet formulas.
func csvText(text string) string {
	if text != "" && strings.ContainsRune("=+-@\t\r", rune(text[0])) {
		text = "'" + text
	}
	if strings.ContainsAny(text, ",\"\n\r") {
		text = "\"" + strings.ReplaceAll(text, "\"", "\"\"") + "\""
	}
	return text
}
