package implement

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/zhiyunliu/glue/xdb"
)

// rowsErrDriverName 测试用伪驱动名称
const rowsErrDriverName = "glue_rows_err_test"

// errMidStream 模拟结果集读取到一半时发生的错误（连接中断、超时、ctx 取消等）
var errMidStream = errors.New("mid stream broken")

func init() {
	sql.Register(rowsErrDriverName, rowsErrDriver{})
}

// rowsErrDriver 伪驱动：查询语句格式为 "{行数}:{ok|err}"
// 先返回指定行数的数据，ok 表示随后正常结束，err 表示随后返回 errMidStream
type rowsErrDriver struct{}

func (rowsErrDriver) Open(string) (driver.Conn, error) { return rowsErrConn{}, nil }

type rowsErrConn struct{}

func (rowsErrConn) Prepare(query string) (driver.Stmt, error) { return rowsErrStmt{query: query}, nil }
func (rowsErrConn) Close() error                              { return nil }
func (rowsErrConn) Begin() (driver.Tx, error)                 { return nil, errors.New("not supported") }

type rowsErrStmt struct {
	query string
}

func (rowsErrStmt) Close() error  { return nil }
func (rowsErrStmt) NumInput() int { return -1 }
func (rowsErrStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("not supported")
}

func (s rowsErrStmt) Query([]driver.Value) (driver.Rows, error) {
	countStr, mode, ok := strings.Cut(s.query, ":")
	if !ok {
		return nil, errors.New("invalid query: " + s.query)
	}
	count, err := strconv.Atoi(countStr)
	if err != nil {
		return nil, err
	}
	return &rowsErrRows{total: count, fail: mode == "err"}, nil
}

type rowsErrRows struct {
	total int
	next  int
	fail  bool
}

func (r *rowsErrRows) Columns() []string { return []string{"id", "name"} }
func (r *rowsErrRows) Close() error      { return nil }

func (r *rowsErrRows) Next(dest []driver.Value) error {
	if r.next >= r.total {
		if r.fail {
			return errMidStream
		}
		return io.EOF
	}
	r.next++
	dest[0] = int64(r.next)
	dest[1] = "name" + strconv.Itoa(r.next)
	return nil
}

// openRows 执行伪查询并返回结果集
func openRows(t *testing.T, query string) *sql.Rows {
	t.Helper()
	db, err := sql.Open(rowsErrDriverName, "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	rows, err := db.Query(query)
	if err != nil {
		_ = db.Close()
		t.Fatalf("db.Query(%q): %v", query, err)
	}
	t.Cleanup(func() {
		_ = rows.Close()
		_ = db.Close()
	})
	return rows
}

type rowsErrItem struct {
	Id   int64  `json:"id"`
	Name string `json:"name"`
}

// collectReader 收集所有行的 DataRowReader 实现
type collectReader struct {
	items  []*rowsErrItem
	closed int
}

var _ xdb.DataRowReader = (*collectReader)(nil)

func (r *collectReader) GetNewRow() any { return &rowsErrItem{} }

func (r *collectReader) PresentRow(data any) error {
	r.items = append(r.items, data.(*rowsErrItem))
	return nil
}

func (r *collectReader) GetNext() (any, bool) { return nil, false }

func (r *collectReader) Close() error {
	r.closed++
	return nil
}

// assertResult 校验返回的错误：wantErr 为 nil 时要求成功，否则要求 errors.Is 匹配
func assertResult(t *testing.T, err, wantErr error) {
	t.Helper()
	if wantErr == nil {
		if err != nil {
			t.Fatalf("期望成功, 实际 err=%v", err)
		}
		return
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("期望 err=%v, 实际 err=%v", wantErr, err)
	}
}

func TestResolveRows_RowsErr(t *testing.T) {
	tests := []struct {
		query   string
		wantLen int
		wantErr error
	}{
		{query: "2:ok", wantLen: 2},
		{query: "2:err", wantErr: errMidStream},
		{query: "0:err", wantErr: errMidStream},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			got, err := ResolveRows("", openRows(t, tt.query))
			assertResult(t, err, tt.wantErr)
			if tt.wantErr == nil && len(got) != tt.wantLen {
				t.Fatalf("期望 %d 行, 实际 %d 行", tt.wantLen, len(got))
			}
		})
	}
}

func TestResolveMultiRows_RowsErr(t *testing.T) {
	_, err := ResolveMultiRows("", openRows(t, "2:err"))
	assertResult(t, err, errMidStream)

	got, err := ResolveMultiRows("", openRows(t, "2:ok"))
	assertResult(t, err, nil)
	if len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("期望 1 个结果集 2 行, 实际 %v", got)
	}
}

func TestResolveFirstRow_RowsErr(t *testing.T) {
	_, err := ResolveFirstRow("", openRows(t, "0:err"))
	assertResult(t, err, errMidStream)

	got, err := ResolveFirstRow("", openRows(t, "0:ok"))
	assertResult(t, err, nil)
	if len(got) != 0 {
		t.Fatalf("期望空行, 实际 %v", got)
	}
}

func TestResolveScalar_RowsErr(t *testing.T) {
	_, err := ResolveScalar("", openRows(t, "0:err"))
	assertResult(t, err, errMidStream)

	got, err := ResolveScalar("", openRows(t, "0:ok"))
	assertResult(t, err, nil)
	if got != nil {
		t.Fatalf("期望 nil, 实际 %v", got)
	}
}

func TestResolveFirstDataResult_RowsErr(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		result  func() any
		wantErr error
	}{
		{name: "struct-读取出错", query: "0:err", result: func() any { return &rowsErrItem{} }, wantErr: errMidStream},
		{name: "struct-空结果", query: "0:ok", result: func() any { return &rowsErrItem{} }, wantErr: xdb.ErrEmptyError},
		{name: "map-读取出错", query: "0:err", result: func() any { return &map[string]any{} }, wantErr: errMidStream},
		{name: "map-空结果", query: "0:ok", result: func() any { return &map[string]any{} }, wantErr: xdb.ErrEmptyError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ResolveFirstDataResult("", openRows(t, tt.query), tt.result())
			assertResult(t, err, tt.wantErr)
		})
	}
}

func TestResolveRowsDataResult_Slice_RowsErr(t *testing.T) {
	var structs []rowsErrItem
	assertResult(t, ResolveRowsDataResult("", openRows(t, "2:err"), &structs), errMidStream)

	var structPtrs []*rowsErrItem
	assertResult(t, ResolveRowsDataResult("", openRows(t, "2:err"), &structPtrs), errMidStream)

	var maps []map[string]any
	assertResult(t, ResolveRowsDataResult("", openRows(t, "2:err"), &maps), errMidStream)

	structs = nil
	assertResult(t, ResolveRowsDataResult("", openRows(t, "2:ok"), &structs), nil)
	if len(structs) != 2 || structs[1].Id != 2 || structs[1].Name != "name2" {
		t.Fatalf("结构体切片结果不符合预期: %+v", structs)
	}
}

func TestResolveRowsDataResult_Reader_RowsErr(t *testing.T) {
	tests := []struct {
		query   string
		wantLen int
		wantErr error
	}{
		{query: "3:ok", wantLen: 3},
		{query: "0:ok", wantLen: 0},
		{query: "2:err", wantLen: 2, wantErr: errMidStream},
		{query: "0:err", wantLen: 0, wantErr: errMidStream},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			reader := &collectReader{}
			err := ResolveRowsDataResult("", openRows(t, tt.query), reader)
			assertResult(t, err, tt.wantErr)
			if len(reader.items) != tt.wantLen {
				t.Fatalf("期望读取 %d 行, 实际 %d 行", tt.wantLen, len(reader.items))
			}
			if reader.closed == 0 {
				t.Fatal("期望 reader.Close 被调用")
			}
		})
	}
}
