// Package file is the Excel / CSV connector (requirements §8). The user
// uploads a file per import; the configuration holds how to read it
// (sheet, header row, delimiter, column mapping, formats), so the same
// layout can be imported again without remapping.
package file

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"swing-lab/internal/connector"
	"swing-lab/internal/schema"
	"swing-lab/internal/tabular"
)

const Type = "file"

// MaxSize caps an upload.
const MaxSize = 64 << 20

type conn struct{}

func init() { connector.Register(conn{}) }

func (conn) Type() string  { return Type }
func (conn) Label() string { return "Excel / CSV file" }
func (conn) Description() string {
	return "Upload an .xlsx or .csv file with one row per candle (timestamp, open, high, low, close, optional volume)."
}

func (conn) Capabilities() connector.Capabilities {
	return connector.Capabilities{History: true, CompleteLoad: true, Volume: true, Upload: true,
		AssetTypes: []string{"any"}}
}

func (conn) Settings() []schema.Field {
	const g = "File"
	return append([]schema.Field{
		{Name: "format", Help: "How to read the uploaded file. 'By file name' uses .xlsx for Excel and anything else as CSV/text.", Label: "File type", Kind: schema.Select, Default: "auto", Group: g,
			Options: []schema.Option{schema.O("auto", "by file name (.xlsx / .csv)"), schema.O("xlsx", "Excel .xlsx"), schema.O("csv", "CSV / text")}},
		{Name: "sheet", Label: "Worksheet", Kind: schema.Text, Group: g, Help: "Excel only: the worksheet (tab) to read, e.g. RTY. Empty = the first sheet. The import preview lists the sheets of the file."},
		{Name: "header_row", Label: "Header row", Kind: schema.Number, Default: "1", Group: g, Help: "Row number of the column titles (usually 1). Data starts on the next row. 0 = the file has no titles; columns are then named A, B, C …"},
		{Name: "delimiter", Help: "CSV only: the character between values. 'Detect' works for comma, semicolon, tab and pipe.", Label: "CSV delimiter", Kind: schema.Select, Default: "auto", Group: g,
			Options: []schema.Option{schema.O("auto", "detect"), schema.O(",", ", comma"), schema.O(";", "; semicolon"), schema.O("tab", "tab"), schema.O("|", "| pipe")}},
	}, tabular.Fields()...)
}

func (c conn) Test(ctx context.Context, cfg connector.Config, in connector.LoadInput) (string, error) {
	if _, err := tabular.ParseMapping(cfg.Settings); err != nil {
		return "", err
	}
	if in.File == nil {
		return "Settings are valid. Upload a file on the import page to preview it.", nil
	}
	p, err := c.Preview(ctx, cfg, in, 1)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s: %d data rows, columns %s", in.File.Name, p.Total, strings.Join(p.Table.Header, ", ")), nil
}

func (c conn) Preview(ctx context.Context, cfg connector.Config, in connector.LoadInput, n int) (*connector.Preview, error) {
	t, sheets, sheet, err := read(cfg.Settings, in.File)
	if err != nil {
		return nil, err
	}
	p := &connector.Preview{Sheets: sheets, Sheet: sheet, Total: len(t.Rows)}
	sample := *t
	if len(sample.Rows) > n {
		sample.Rows, sample.Lines = sample.Rows[:n], sample.Lines[:n]
	}
	p.Table = &sample
	return p, nil
}

func (c conn) Load(ctx context.Context, cfg connector.Config, in connector.LoadInput) (*connector.Loaded, error) {
	m, err := tabular.ParseMapping(cfg.Settings)
	if err != nil {
		return nil, err
	}
	t, _, _, err := read(cfg.Settings, in.File)
	if err != nil {
		return nil, err
	}
	return &connector.Loaded{Mapping: m, Parsed: m.Parse(t)}, nil
}

// read returns the table, the workbook's sheets and the sheet read.
func read(v schema.Values, f *connector.File) (*tabular.Table, []string, string, error) {
	if f == nil || len(f.Data) == 0 {
		return nil, nil, "", fmt.Errorf("no file uploaded")
	}
	v = schema.WithDefaults(conn{}.Settings(), v)
	header, err := strconv.Atoi(v.Get("header_row"))
	if err != nil || header < 0 {
		return nil, nil, "", fmt.Errorf("header row must be a number ≥ 0")
	}
	format := v.Get("format")
	if format == "auto" {
		format = "csv"
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".xlsx") || strings.HasSuffix(lower, ".xlsm") || bytes.HasPrefix(f.Data, []byte("PK\x03\x04")) {
			format = "xlsx"
		}
	}
	var rows [][]string
	var sheets []string
	sheet := ""
	if format == "xlsx" {
		rows, sheets, sheet, err = readXLSX(f, v.Get("sheet"))
	} else {
		rows, err = readCSV(f, v.Get("delimiter"))
	}
	if err != nil {
		return nil, sheets, sheet, err
	}
	t, err := tabular.FromRows(rows, header)
	if err != nil {
		return nil, sheets, sheet, err
	}
	t.NumericCells = format == "xlsx"
	return t, sheets, sheet, nil
}

func readXLSX(f *connector.File, sheet string) ([][]string, []string, string, error) {
	wb, err := excelize.OpenReader(bytes.NewReader(f.Data))
	if err != nil {
		return nil, nil, "", fmt.Errorf("%s is not a readable .xlsx workbook: %w", f.Name, err)
	}
	defer wb.Close()
	sheets := wb.GetSheetList()
	if len(sheets) == 0 {
		return nil, nil, "", fmt.Errorf("%s has no worksheets", f.Name)
	}
	if sheet == "" {
		sheet = sheets[0]
	}
	found := false
	for _, s := range sheets {
		if strings.EqualFold(s, sheet) {
			sheet, found = s, true
		}
	}
	if !found {
		return nil, sheets, sheet, fmt.Errorf("%s has no sheet %q (sheets: %s)", f.Name, sheet, strings.Join(sheets, ", "))
	}
	// Raw values: numbers unformatted, dates as Excel serials.
	rows, err := wb.GetRows(sheet, excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, sheets, sheet, fmt.Errorf("%s: reading sheet %q: %w", f.Name, sheet, err)
	}
	for i := range rows {
		for j := range rows[i] {
			rows[i][j] = strings.TrimSpace(rows[i][j])
		}
	}
	return rows, sheets, sheet, nil
}

func readCSV(f *connector.File, delim string) ([][]string, error) {
	data := bytes.TrimPrefix(f.Data, []byte(string(rune(0xFEFF))))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.TrimLeadingSpace = true
	switch delim {
	case "", "auto":
		r.Comma = detectDelimiter(data)
	case "tab":
		r.Comma = '\t'
	default:
		r.Comma = []rune(delim)[0]
	}
	var rows [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		// encoding/csv skips blank lines; pad them back so row positions
		// stay the file's line numbers in messages.
		line, _ := r.FieldPos(0)
		for len(rows) < line-1 {
			rows = append(rows, nil)
		}
		rows = append(rows, rec)
	}
	return rows, nil
}

// detectDelimiter picks the most frequent candidate on the first
// non-empty line. A semicolon wins over a comma when both appear, since
// "1,5;2,3" is a decimal-comma file.
func detectDelimiter(data []byte) rune {
	line := ""
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			line = l
			break
		}
	}
	best, n := ',', 0
	for _, c := range []rune{';', '\t', '|', ','} {
		if k := strings.Count(line, string(c)); k > n {
			best, n = c, k
		}
	}
	if strings.Contains(line, ";") {
		return ';'
	}
	return best
}
