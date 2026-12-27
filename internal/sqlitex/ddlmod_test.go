package sqlitex

import (
	"strings"
	"testing"

	"gorm.io/gorm/migrator"
)

// TestParseDDLColumnsAndConstraints 解析列/约束/默认值/长度，及索引与非法 DDL 分支。
func TestParseDDLColumnsAndConstraints(t *testing.T) {
	tableSQL := "CREATE TABLE `t` (`id` integer PRIMARY KEY, `name` varchar(64) NOT NULL, " +
		"`email` text UNIQUE, `score` int DEFAULT 5, `q` text DEFAULT NULL, " +
		"`c` int CHECK (c > 0), `g` int GENERATED ALWAYS AS (1) STORED, " +
		"CONSTRAINT `uni_t_name` UNIQUE (`name`), PRIMARY KEY (`id`, `name`))"
	idxSQL := "CREATE UNIQUE INDEX idx_t_name ON t (name)"

	d, err := parseDDL(tableSQL, idxSQL)
	if err != nil {
		t.Fatalf("parseDDL: %v", err)
	}
	if d.head != "CREATE TABLE `t`" {
		t.Fatalf("head = %q", d.head)
	}
	byName := map[string]migrator.ColumnType{}
	for _, c := range d.columns {
		byName[c.NameValue.String] = c
	}
	if len(byName) != 7 {
		t.Fatalf("columns = %d, want 7: %+v", len(byName), byName)
	}
	if c := byName["id"]; !c.PrimaryKeyValue.Bool {
		t.Fatal("id 应标记主键")
	}
	if c := byName["name"]; c.NullableValue.Bool || !c.UniqueValue.Bool {
		t.Fatalf("name 应 NOT NULL + 表级 UNIQUE: nullable=%v unique=%v", c.NullableValue, c.UniqueValue)
	}
	if c := byName["email"]; !c.UniqueValue.Bool {
		t.Fatal("email 应标记 UNIQUE")
	}
	if c := byName["score"]; !c.DefaultValueValue.Valid || c.DefaultValueValue.String != "5" {
		t.Fatalf("score 默认值 = %+v", c.DefaultValueValue)
	}
	if c := byName["q"]; c.DefaultValueValue.Valid {
		t.Fatalf("DEFAULT NULL 不应记默认值: %+v", c.DefaultValueValue)
	}
	if c := byName["name"]; c.DataTypeValue.String != "varchar" || c.LengthValue.Int64 != 64 {
		t.Fatalf("name 类型/长度 = %q/%d", c.DataTypeValue.String, c.LengthValue.Int64)
	}
	if !strings.Contains(d.compile(), "CONSTRAINT `uni_t_name` UNIQUE") {
		t.Fatalf("compile 丢约束: %s", d.compile())
	}

	if _, err := parseDDL("CREATE TABLE t (a int (b)"); err == nil {
		t.Fatal("括号不平衡应报错")
	}
	if _, err := parseDDL("NOT A DDL"); err == nil {
		t.Fatal("非法 DDL 应报错")
	}
	// 仅索引 DDL（无表体）可解析出空 ddl 且不报错。
	if d, err := parseDDL(idxSQL); err != nil || d == nil || len(d.fields) != 0 {
		t.Fatalf("只解析索引 DDL: d=%+v err=%v", d, err)
	}
}

// TestDDLCloneCompileAndTableRename 克隆独立性 / 空字段 compile / 表名重写成功与失败。
func TestDDLCloneCompileAndTableRename(t *testing.T) {
	orig := &ddl{head: "CREATE TABLE `widgets`", fields: []string{"`id` integer"}}
	copied := orig.clone()
	copied.fields[0] = "`id` bigint"
	if orig.fields[0] != "`id` integer" {
		t.Fatal("clone 与源共享 fields 底层数组")
	}
	if got := orig.compile(); got != "CREATE TABLE `widgets` (`id` integer)" {
		t.Fatalf("compile = %q", got)
	}
	if got := (&ddl{head: "CREATE TABLE `w`"}).compile(); got != "CREATE TABLE `w`" {
		t.Fatalf("空字段 compile = %q", got)
	}
	if err := orig.renameTable("widgets__temp", "widgets"); err != nil {
		t.Fatalf("renameTable: %v", err)
	}
	if !strings.Contains(orig.head, "widgets__temp") {
		t.Fatalf("renameTable head = %q", orig.head)
	}
	if err := orig.renameTable("x", "missing"); err == nil {
		t.Fatal("源表名缺失应报错")
	}
}

// TestDDLConstraintAndColumnHelpers add/remove 约束与列 helpers 的成功/失败返回。
func TestDDLConstraintAndColumnHelpers(t *testing.T) {
	d := &ddl{fields: []string{
		"`id` integer",
		"`age` int",
		"CONSTRAINT `c1` UNIQUE (`id`)",
		"PRIMARY KEY (`id`)",
		"CHECK (length(name) > 0)",
		"`g` int GENERATED ALWAYS AS (1) STORED",
	}}

	d.addConstraint("c1", "CONSTRAINT `c1` UNIQUE (`id`,`age`)")
	if d.fields[2] != "CONSTRAINT `c1` UNIQUE (`id`,`age`)" {
		t.Fatalf("addConstraint 未替换已有约束: %q", d.fields[2])
	}
	d.addConstraint("c2", "CONSTRAINT `c2` UNIQUE (`age`)")
	if !d.removeConstraint("c2") {
		t.Fatal("removeConstraint(c2) = false")
	}
	if d.removeConstraint("nope") {
		t.Fatal("removeConstraint(nope) = true")
	}
	cols := d.getColumns()
	for _, skipped := range []string{"PRIMARY KEY", "CHECK", "CONSTRAINT", "GENERATED"} {
		if strings.Contains(strings.Join(cols, ","), skipped) {
			t.Fatalf("getColumns 未跳过 %s: %v", skipped, cols)
		}
	}
	if !strings.Contains(strings.Join(cols, ","), "`id`") || !strings.Contains(strings.Join(cols, ","), "`age`") {
		t.Fatalf("getColumns 缺列: %v", cols)
	}

	if !d.removeColumn("age") {
		t.Fatal("removeColumn(age) = false")
	}
	if d.removeColumn("age") {
		t.Fatal("重复 removeColumn(age) 应为 false")
	}
}
