package sqlitex

import (
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type widget struct {
	ID   uint   `gorm:"primaryKey"`
	Name string `gorm:"size:64"`
	Age  int
	Tag  string `gorm:"index:idx_tag"`
}

func (widget) TableName() string { return "widgets" }

type widgetV2 struct {
	ID    uint   `gorm:"primaryKey"`
	Name  string `gorm:"size:64"`
	Age   string `gorm:"type:text"`
	Tag   string `gorm:"index:idx_tag"`
	Extra string `gorm:"column:extra_col"`
}

func (widgetV2) TableName() string { return "widgets" }

type consModel struct {
	ID    uint   `gorm:"primaryKey"`
	Email string `gorm:"unique"`
}

func (consModel) TableName() string { return "cons_models" }

// TestMigratorSQLiteSurface 迁移器行为面：表/列/索引/约束/改列删列重建表。
func TestMigratorSQLiteSurface(t *testing.T) {
	db := openMem(t)
	if err := db.AutoMigrate(&widget{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	sm := db.Migrator().(Migrator)
	if !sm.HasTable(&widget{}) {
		t.Fatal("HasTable(widgets) = false")
	}
	tables, err := sm.GetTables()
	if err != nil || !containsStr(tables, "widgets") {
		t.Fatalf("GetTables = %v err=%v", tables, err)
	}
	if !sm.HasColumn(&widget{}, "name") || sm.HasColumn(&widget{}, "nope") {
		t.Fatal("HasColumn 判据不符")
	}
	cts, err := sm.ColumnTypes(&widget{})
	if err != nil || len(cts) == 0 {
		t.Fatalf("ColumnTypes = %v err=%v", cts, err)
	}
	if err := db.Create(&widget{Name: "a", Age: 3, Tag: "x"}).Error; err != nil {
		t.Fatal(err)
	}

	// 索引：Has/Create/Rename/Drop/GetIndexes。
	if !sm.HasIndex(&widget{}, "idx_tag") {
		t.Fatal("HasIndex(idx_tag) = false")
	}
	if err := sm.RenameIndex(&widget{}, "idx_tag", "idx_tag_renamed"); err != nil {
		t.Fatalf("RenameIndex: %v", err)
	}
	if !sm.HasIndex(&widget{}, "idx_tag_renamed") || sm.HasIndex(&widget{}, "idx_tag") {
		t.Fatal("RenameIndex 后索引名不符")
	}
	if err := sm.DropIndex(&widget{}, "idx_tag_renamed"); err != nil {
		t.Fatalf("DropIndex: %v", err)
	}
	if sm.HasIndex(&widget{}, "idx_tag") {
		t.Fatal("DropIndex 后索引仍在")
	}
	if err := sm.CreateIndex(&widget{}, "idx_tag"); err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}
	indexes, err := sm.GetIndexes(&widget{})
	if err != nil || len(indexes) == 0 {
		t.Fatalf("GetIndexes = %v err=%v", indexes, err)
	}
	opts := sm.BuildIndexOptions([]schema.IndexOption{
		{Field: &schema.Field{DBName: "name"}},
		{Field: &schema.Field{DBName: "tag"}, Expression: "lower(tag)", Collate: "NOCASE", Sort: "DESC"},
	}, &gorm.Statement{DB: db})
	if len(opts) != 2 {
		t.Fatalf("BuildIndexOptions = %v", opts)
	}

	// 改列（重建表）+ 加列 + 删列：数据保留。
	if err := sm.AlterColumn(&widgetV2{}, "Age"); err != nil {
		t.Fatalf("AlterColumn: %v", err)
	}
	if err := sm.AddColumn(&widgetV2{}, "Extra"); err != nil {
		t.Fatalf("AddColumn: %v", err)
	}
	if !sm.HasColumn(&widgetV2{}, "extra_col") {
		t.Fatal("AddColumn 未生效")
	}
	if err := sm.DropColumn(&widget{}, "Age"); err != nil {
		t.Fatalf("DropColumn: %v", err)
	}
	if sm.HasColumn(&widget{}, "age") {
		t.Fatal("DropColumn 未生效")
	}
	var got widgetV2
	if err := db.First(&got).Error; err != nil || got.Name != "a" {
		t.Fatalf("重建表后数据丢失: %+v err=%v", got, err)
	}

	// 约束：Drop/Create/Has。
	if err := db.AutoMigrate(&consModel{}); err != nil {
		t.Fatalf("automigrate cons: %v", err)
	}
	uniName := db.NamingStrategy.UniqueName("cons_models", "email")
	if !sm.HasConstraint(&consModel{}, uniName) {
		t.Fatalf("HasConstraint(%s) = false", uniName)
	}
	if err := sm.DropConstraint(&consModel{}, uniName); err != nil {
		t.Fatalf("DropConstraint: %v", err)
	}
	if sm.HasConstraint(&consModel{}, uniName) {
		t.Fatal("DropConstraint 后约束仍在")
	}
	if err := sm.CreateConstraint(&consModel{}, uniName); err != nil {
		t.Fatalf("CreateConstraint: %v", err)
	}
	if !sm.HasConstraint(&consModel{}, uniName) {
		t.Fatal("CreateConstraint 未生效")
	}

	if got := sm.CurrentDatabase(); got != "main" {
		t.Fatalf("CurrentDatabase = %q", got)
	}
	// 外键开关两条路径（enabled=1 时关闭执行后恢复）。
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatal(err)
	}
	if err := sm.RunWithoutForeignKey(func() error {
		var enabled int
		if err := db.Raw("PRAGMA foreign_keys").Scan(&enabled).Error; err != nil {
			return err
		}
		if enabled != 0 {
			t.Fatal("RunWithoutForeignKey 期间 foreign_keys 应关闭")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var restored int
	if err := db.Raw("PRAGMA foreign_keys").Scan(&restored).Error; err != nil || restored != 1 {
		t.Fatalf("RunWithoutForeignKey 后 foreign_keys 应恢复: %d err=%v", restored, err)
	}

	if err := sm.DropTable(&widgetV2{}); err != nil {
		t.Fatalf("DropTable: %v", err)
	}
	if sm.HasTable(&widgetV2{}) {
		t.Fatal("DropTable 后表仍在")
	}
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// TestQuoteToAndBindVarTo 标识符引用边界（反引号/点号路径）。
func TestQuoteToAndBindVarTo(t *testing.T) {
	db := openMem(t)
	stmt := &gorm.Statement{DB: db}
	d := Dialector{}
	d.QuoteTo(stmt, "a.b`c")
	if got := stmt.SQL.String(); got == "" {
		t.Fatal("QuoteTo 未写出")
	}
	stmt.SQL.Reset()
	d.BindVarTo(stmt, stmt, nil)
	if stmt.SQL.String() != "?" {
		t.Fatalf("BindVarTo = %q", stmt.SQL.String())
	}
	stmt.SQL.Reset()
	d.QuoteTo(stmt, "``")
}
