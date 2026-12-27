package sqlitex

import (
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type allTypes struct {
	ID        uint   `gorm:"primaryKey;autoIncrement"`
	Name      string `gorm:"size:64;not null;uniqueIndex:uni_alltypes_name"`
	Active    bool
	Score     float64
	When      time.Time
	WhenFixed time.Time `gorm:"type:timestamp"`
	Data      []byte
	Count     int64
	weird     string `gorm:"column:weird_col"`
}

func (allTypes) TableName() string { return "all_types" }

func openMem(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	return db
}

// TestOpenCRUDAndClauseBuilders 方言基线：建模/增删改查/SavePoint/Explain/
// LIMIT+Locking clause 形态（glebarez 行为面在 modernc 上等价）。
func TestOpenCRUDAndClauseBuilders(t *testing.T) {
	db := openMem(t)
	if err := db.AutoMigrate(&allTypes{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	row := allTypes{
		Name: "alpha", Active: true, Score: 1.5,
		When:      time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		WhenFixed: time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC),
		Data:      []byte("blob"), Count: 7, weird: "w",
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	if row.ID == 0 {
		t.Fatal("自增主键未回填")
	}
	var got allTypes
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatalf("first: %v", err)
	}
	if got.Name != "alpha" || got.Count != 7 || string(got.Data) != "blob" {
		t.Fatalf("读回不符: %+v", got)
	}
	if err := db.Model(&got).Update("count", 8).Error; err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := db.Delete(&got).Error; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := db.First(&allTypes{}, row.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("删除后应 ErrRecordNotFound: %v", err)
	}

	// SavePoint / RollbackTo（Dialector 保存点接口）。
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	if err := tx.Exec("CREATE TABLE sp_test (id INTEGER PRIMARY KEY, v TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.SavePoint("sp1").Error; err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	if err := tx.Exec("INSERT INTO sp_test (id, v) VALUES (1, 'kept')").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.RollbackTo("sp1").Error; err != nil {
		t.Fatalf("rollback to savepoint: %v", err)
	}
	var n int64
	if err := tx.Raw("SELECT COUNT(*) FROM sp_test").Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("回滚到保存点后应无行，实得 %d", n)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}

	// LIMIT/OFFSET + 行锁 clause（SQLite 不支持 FOR UPDATE，应被省略）。
	var out []allTypes
	stmt := db.Session(&gorm.Session{DryRun: true}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Limit(5).Offset(2).Find(&out).Statement
	sqlStr := stmt.SQL.String()
	if !strings.Contains(sqlStr, "LIMIT 5 OFFSET 2") {
		t.Fatalf("LIMIT 子句不符: %s", sqlStr)
	}
	if strings.Contains(strings.ToUpper(sqlStr), "FOR UPDATE") {
		t.Fatalf("SQLite 不得输出 FOR UPDATE: %s", sqlStr)
	}
	if d := (Dialector{}); d.Explain("SELECT ?", 1) == "" {
		t.Fatal("Explain 不应为空")
	}
	if compareVersion("3.35.0", "3.35.0") != 0 || compareVersion("3.36.0", "3.35.0") != 1 || compareVersion("3.34.0", "3.35.0") != -1 {
		t.Fatal("compareVersion 判据漂移")
	}
}

// TestTranslateErrors 驱动错误 → gorm 哨兵（唯一/主键/外键）。
func TestTranslateErrors(t *testing.T) {
	db, err := gorm.Open(Open(":memory:"), &gorm.Config{
		Logger:         logger.Default.LogMode(logger.Silent),
		TranslateError: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatal(err)
	}
	type parent struct {
		ID int `gorm:"primaryKey"`
	}
	type child struct {
		ID       int `gorm:"primaryKey"`
		ParentID int
		Tag      string `gorm:"unique"`
	}
	if err := db.AutoMigrate(&parent{}, &child{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	if err := db.Create(&parent{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&child{ID: 1, ParentID: 1, Tag: "a"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&child{ID: 2, ParentID: 1, Tag: "a"}).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("唯一约束应翻译为 ErrDuplicatedKey: %v", err)
	}
	if err := db.Create(&child{ID: 1, ParentID: 1, Tag: "b"}).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("主键冲突应翻译为 ErrDuplicatedKey: %v", err)
	}
	if err := db.Exec("CREATE TABLE fk_child (id INTEGER PRIMARY KEY, pid INTEGER REFERENCES parents(id))").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO fk_child (id, pid) VALUES (1, 999)").Error; !errors.Is(err, gorm.ErrForeignKeyViolated) {
		t.Fatalf("外键约束应翻译为 ErrForeignKeyViolated: %v", err)
	}
	plain := errors.New("plain")
	if got := (Dialector{}).Translate(plain); !errors.Is(got, plain) {
		t.Fatalf("非驱动错误应原样返回: %v", got)
	}
}

// TestDSNPragmas 打开文件库并带 _pragma 参数（store_open/dbcopy 同形态）。
func TestDSNPragmas(t *testing.T) {
	dsn := t.TempDir() + "/argus.db?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := gorm.Open(Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open file dsn: %v", err)
	}
	var mode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&mode).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode 应为 wal: %q", mode)
	}
	var busy int
	if err := db.Raw("PRAGMA busy_timeout").Scan(&busy).Error; err != nil {
		t.Fatal(err)
	}
	if busy != 10000 {
		t.Fatalf("busy_timeout 应为 10000: %d", busy)
	}
	if err := db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
}
