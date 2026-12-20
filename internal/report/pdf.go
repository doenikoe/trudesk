package report

import (
	"bytes"
	"fmt"
	"strings"
)

func pdfEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			if r >= 32 && r <= 126 {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	return b.String()
}

// RenderPDF builds a lightweight pure-Go single-page PDF 1.4 summary report
// without any headless Chromium, Puppeteer, or external binary dependency.
func RenderPDF(sum Summary) []byte {
	lines := make([]string, 0, 32)
	lines = append(lines, "Trudesk Go - Support Summary Report")

	period := "All Time"
	if sum.Period.From != nil || sum.Period.To != nil {
		from := "Start"
		to := "Now"
		if sum.Period.From != nil {
			from = sum.Period.From.UTC().Format("2006-01-02")
		}
		if sum.Period.To != nil {
			to = sum.Period.To.UTC().Format("2006-01-02")
		}
		period = fmt.Sprintf("%s to %s", from, to)
	}
	lines = append(lines, "Period: "+period)
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("Total: %d  |  Open: %d  |  Pending: %d  |  Resolved: %d  |  Closed: %d",
		sum.Total, sum.Open, sum.Pending, sum.Resolved, sum.Closed))
	lines = append(lines, "")

	appendSection := func(title string, items []BreakdownItem) {
		lines = append(lines, title)
		if len(items) == 0 {
			lines = append(lines, "  (none)")
		} else {
			for _, it := range items {
				lines = append(lines, fmt.Sprintf("  - %s: %d", it.Label, it.Count))
			}
		}
		lines = append(lines, "")
	}

	appendSection("By Priority:", sum.ByPriority)
	appendSection("By Agent:", sum.ByAgent)
	appendSection("By Team:", sum.ByTeam)

	var stream strings.Builder
	stream.WriteString("BT\n/F1 11 Tf\n14 TL\n50 760 Td\n")
	for i, line := range lines {
		if i > 0 {
			stream.WriteString("T*\n")
		}
		fmt.Fprintf(&stream, "(%s) Tj\n", pdfEscape(line))
	}
	stream.WriteString("ET\n")
	content := stream.String()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")

	offsets := make([]int, 6)
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	xrefOffset := buf.Len()
	buf.WriteString("xref\n0 6\n")
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOffset)
	return buf.Bytes()
}
