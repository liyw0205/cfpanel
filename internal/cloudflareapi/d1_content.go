package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const D1PageSize = 50
const D1MaxOffset = 1000000

var ErrD1Input = errors.New("D1 表名、分页或 SQL 操作参数无效")
var ErrD1TableMissing = errors.New("D1 表或视图已不存在，请刷新表列表")

type D1Table struct {
	Name string `json:"name"`
	Type string `json:"type"`
	SQL  string `json:"sql"`
}

type D1TablesPage struct {
	Items   []D1Table `json:"items"`
	Offset  int       `json:"offset"`
	HasMore bool      `json:"hasMore"`
}

// Each cell is a JSON string, preserving numeric literals through browser decoding.
type D1RowsPage struct {
	Table   D1Table    `json:"table"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
	Offset  int        `json:"offset"`
	HasMore bool       `json:"hasMore"`
}

func ValidD1Table(name string) bool {
	return name != "" && len(name) <= 1024 && utf8.ValidString(name) && !strings.ContainsRune(name, 0) && !strings.HasPrefix(strings.ToLower(name), "sqlite_") && !strings.HasPrefix(strings.ToLower(name), "_cf_")
}

func d1Endpoint(accountID, databaseID string) (string, error) {
	base, err := resourceEndpoint(accountID, "d1")
	if err != nil || !ValidResourceReference("d1", databaseID, "") {
		return "", ErrWorkerResource
	}
	return base + "/" + databaseID, nil
}

type d1RawResult struct {
	Success bool `json:"success"`
	Results struct {
		Columns []string            `json:"columns"`
		Rows    [][]json.RawMessage `json:"rows"`
	} `json:"results"`
	Meta struct {
		ChangedDB   bool  `json:"changed_db"`
		Changes     int64 `json:"changes"`
		RowsWritten int64 `json:"rows_written"`
	} `json:"meta"`
}

// Only fixed SELECT statements constructed here reach /raw. There is no arbitrary SQL endpoint.
func (c *Client) d1Read(ctx context.Context, token, accountID, databaseID, sql string, params []string) (d1RawResult, error) {
	endpoint, err := d1Endpoint(accountID, databaseID)
	if err != nil {
		return d1RawResult{}, err
	}
	var result []d1RawResult
	_, err = c.JSON(ctx, token, http.MethodPost, endpoint+"/raw", map[string]any{"sql": sql, "params": params}, &result)
	if err != nil {
		return d1RawResult{}, err
	}
	invalid := &Error{Status: 200, InvalidResponse: true}
	if len(result) != 1 || !result[0].Success || result[0].Meta.ChangedDB || result[0].Meta.Changes != 0 || result[0].Meta.RowsWritten != 0 {
		return d1RawResult{}, invalid
	}
	value := result[0]
	if value.Results.Columns == nil || value.Results.Rows == nil || len(value.Results.Columns) > 2000 || len(value.Results.Rows) > D1PageSize+1 {
		return d1RawResult{}, invalid
	}
	for _, row := range value.Results.Rows {
		if len(row) != len(value.Results.Columns) {
			return d1RawResult{}, invalid
		}
	}
	return value, nil
}

const d1SchemaSelect = `SELECT name, type, sql FROM sqlite_master WHERE type IN ('table', 'view') AND lower(name) NOT GLOB 'sqlite_*' AND lower(name) NOT GLOB '_cf_*'`

func d1Tables(result d1RawResult) ([]D1Table, error) {
	if strings.Join(result.Results.Columns, "\x00") != "name\x00type\x00sql" {
		return nil, &Error{Status: 200, InvalidResponse: true}
	}
	items := make([]D1Table, 0, len(result.Results.Rows))
	seen := map[string]bool{}
	for _, row := range result.Results.Rows {
		var table D1Table
		if json.Unmarshal(row[0], &table.Name) != nil || json.Unmarshal(row[1], &table.Type) != nil || json.Unmarshal(row[2], &table.SQL) != nil || !ValidD1Table(table.Name) || seen[table.Name] || table.Type != "table" && table.Type != "view" {
			return nil, &Error{Status: 200, InvalidResponse: true}
		}
		seen[table.Name] = true
		items = append(items, table)
	}
	return items, nil
}

func (c *Client) ListD1Tables(ctx context.Context, token, accountID, databaseID string, offset int) (D1TablesPage, error) {
	if offset < 0 || offset > D1MaxOffset {
		return D1TablesPage{}, ErrD1Input
	}
	result, err := c.d1Read(ctx, token, accountID, databaseID, d1SchemaSelect+" ORDER BY name COLLATE BINARY LIMIT ? OFFSET ?", []string{strconv.Itoa(D1PageSize + 1), strconv.Itoa(offset)})
	if err != nil {
		return D1TablesPage{}, err
	}
	items, err := d1Tables(result)
	if err != nil {
		return D1TablesPage{}, err
	}
	page := D1TablesPage{Items: items, Offset: offset, HasMore: len(items) > D1PageSize}
	if page.HasMore {
		page.Items = items[:D1PageSize]
	}
	return page, nil
}

func (c *Client) ReadD1Rows(ctx context.Context, token, accountID, databaseID, table string, offset int) (D1RowsPage, error) {
	if !ValidD1Table(table) || offset < 0 || offset > D1MaxOffset {
		return D1RowsPage{}, ErrD1Input
	}
	schema, err := c.d1Read(ctx, token, accountID, databaseID, d1SchemaSelect+" AND name = ? LIMIT 1", []string{table})
	if err != nil {
		return D1RowsPage{}, err
	}
	items, err := d1Tables(schema)
	if err != nil {
		return D1RowsPage{}, err
	}
	if len(items) != 1 || items[0].Name != table {
		return D1RowsPage{}, ErrD1TableMissing
	}
	// SQLite identifiers cannot use bind parameters. Quote the full, verified name as one identifier.
	sql := `SELECT * FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" LIMIT ? OFFSET ?`
	result, err := c.d1Read(ctx, token, accountID, databaseID, sql, []string{strconv.Itoa(D1PageSize + 1), strconv.Itoa(offset)})
	if err != nil {
		return D1RowsPage{}, err
	}
	page := D1RowsPage{Table: items[0], Columns: result.Results.Columns, Rows: make([][]string, 0), Offset: offset, HasMore: len(result.Results.Rows) > D1PageSize}
	for index, row := range result.Results.Rows {
		if index == D1PageSize {
			break
		}
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = string(cell)
		}
		page.Rows = append(page.Rows, cells)
	}
	return page, nil
}
