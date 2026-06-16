package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"
)

// ============================================================
// 数据结构定义
// ============================================================

// Column 描述一个字段
type Column struct {
	Name       string // 字段名
	Position   int    // 位置序号
	Type       string // 数据类型, 如 int, varchar(100), mediumtext
	Null       string // YES / NO
	Key        string // PRI / UNI / MUL / ""
	Default    sql.NullString
	Extra      string // auto_increment 等
	Definition string // 完整定义(用于 ADD COLUMN), 不含字段名
}

// Index 描述一个索引
type Index struct {
	Name      string
	Columns   []string
	IsUnique  bool
	IsPrimary bool
	Type      string // BTREE / FULLTEXT
}

// Table 描述一张表的结构
type Table struct {
	Name    string
	Columns map[string]*Column
	Indexes map[string]*Index
	Engine  string
	Charset string
	Collate string
}

// ============================================================
// 主函数
// ============================================================

func main() {
	// 默认配置
	schemaFile := "../../schema.sql"
	outputFile := ""
	localDB := "kaoshi"
	refName := "本地 kaoshi 数据库"
	fileName := "schema.sql(服务器)"
	envFile := "../../.env"

	// 命令行参数
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f", "--file":
			if i+1 < len(args) {
				schemaFile = args[i+1]
				i++
			}
		case "-o", "--output":
			if i+1 < len(args) {
				outputFile = args[i+1]
				i++
			}
		case "-d", "--database":
			if i+1 < len(args) {
				localDB = args[i+1]
				i++
			}
		case "-h", "--help":
			printUsage()
			return
		}
	}

	// 转为绝对路径
	absSchema, err := filepath.Abs(schemaFile)
	if err != nil {
		fmt.Printf("解析 schema 文件路径失败: %v\n", err)
		os.Exit(1)
	}
	if _, err := os.Stat(absSchema); os.IsNotExist(err) {
		fmt.Printf("schema 文件不存在: %s\n", absSchema)
		os.Exit(1)
	}

	// 默认输出文件
	if outputFile == "" {
		ts := time.Now().Format("20060102_150405")
		outputFile = "schema_diff_" + ts + ".sql"
	}

	// 加载 .env
	if envPath, err := filepath.Abs(envFile); err == nil {
		if _, err := os.Stat(envPath); err == nil {
			_ = godotenv.Load(envPath)
		}
	}

	// 数据库配置
	host := getEnv("DB_HOST", "127.0.0.1")
	port := getEnv("DB_PORT", "3306")
	user := getEnv("DB_USER", "root")
	pass := getEnv("DB_PASS", "root")
	if localDB == "" {
		localDB = getEnv("DB_NAME", "kaoshi")
	}

	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=true",
		user, pass, host, port, "information_schema")

	fmt.Printf("=== Schema Diff Tool ===\n")
	fmt.Printf("本地数据库 (最新结构): %s\n", localDB)
	fmt.Printf("schema 文件 (待同步):  %s\n", absSchema)
	fmt.Printf("输出文件:              %s\n\n", outputFile)

	// 连接 MySQL (连到目标库, SHOW CREATE TABLE 需在库内执行)
	dsn = fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=true",
		user, pass, host, port, localDB)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		fmt.Printf("连接数据库失败: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		fmt.Printf("无法连接数据库: %v\n", err)
		os.Exit(1)
	}

	// 1. 读取本地数据库最新结构
	fmt.Printf("读取本地数据库 [%s] 结构...\n", localDB)
	localTables, err := readDBSchema(db, localDB)
	if err != nil {
		fmt.Printf("读取本地数据库结构失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  发现 %d 张表\n", len(localTables))

	// 2. 解析 schema.sql 文件
	fmt.Printf("解析 schema 文件...\n")
	fileTables, err := parseSchemaFile(absSchema)
	if err != nil {
		fmt.Printf("解析 schema 文件失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  发现 %d 张表\n\n", len(fileTables))

	// 3. 对比差异并生成 SQL
	sqls := generateDiffSQL(localTables, fileTables, refName, fileName)

	// 4. 写入输出文件
	if err := writeOutput(outputFile, sqls, localTables, fileTables); err != nil {
		fmt.Printf("写入输出文件失败: %v\n", err)
		os.Exit(1)
	}

	if len(sqls) == 0 {
		fmt.Printf("✓ 结构完全一致, 无需变更\n")
	} else {
		fmt.Printf("✓ 发现 %d 处差异, 变更 SQL 已写入: %s\n", len(sqls), outputFile)
	}
}

// ============================================================
// 读取本地数据库结构
// ============================================================

func readDBSchema(db *sql.DB, dbName string) (map[string]*Table, error) {
	tables := make(map[string]*Table)

	// 读取所有表名
	rows, err := db.Query(`
		SELECT TABLE_NAME 
		FROM information_schema.TABLES 
		WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE'`, dbName)
	if err != nil {
		return nil, err
	}
	var tableNames []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		tableNames = append(tableNames, name)
	}
	rows.Close()

	// 对每张表执行 SHOW CREATE TABLE, 拿到完整 DDL 再解析
	// 这样列定义(comment/default 等完整信息)完全保留
	for _, name := range tableNames {
		var tbl, ddl string
		err := db.QueryRow("SHOW CREATE TABLE `"+name+"`").Scan(&tbl, &ddl)
		if err != nil {
			return nil, fmt.Errorf("SHOW CREATE TABLE %s: %w", name, err)
		}
		t := parseCreateTableDDL(name, ddl)
		if t != nil {
			tables[name] = t
		}
	}

	return tables, nil
}

// parseCreateTableDDL 从一条 SHOW CREATE TABLE 的完整 DDL 中解析出表结构
func parseCreateTableDDL(name, ddl string) *Table {
	// 定位 "CREATE TABLE `xxx` (" 之后的 body
	startIdx := strings.Index(ddl, "(")
	endIdx := strings.LastIndex(ddl, ")")
	if startIdx < 0 || endIdx < 0 || endIdx <= startIdx {
		return nil
	}
	body := ddl[startIdx+1 : endIdx]
	opts := ddl[endIdx+1:]
	return parseTableBody(name, body, opts)
}

// ============================================================
// 解析 schema.sql 文件
// ============================================================

var (
	reCreateTable = regexp.MustCompile(`(?i)CREATE TABLE\s+\x60?(\w+)\x60?\s*\(`)
)

func parseSchemaFile(path string) (map[string]*Table, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content := string(data)

	// 提取所有 CREATE TABLE 语句块
	tables := make(map[string]*Table)

	// 找出所有 CREATE TABLE 的位置
	matches := reCreateTable.FindAllStringSubmatchIndex(content, -1)
	for _, m := range matches {
		tableName := content[m[2]:m[3]]
		// 从 '(' 开始找匹配的 ')'
		parenStart := m[1] - 1 // 最后一个 '(' 的位置
		depth := 0
		end := -1
		for i := parenStart; i < len(content); i++ {
			c := content[i]
			if c == '(' {
				depth++
			} else if c == ')' {
				depth--
				if depth == 0 {
					end = i
					break
				}
			}
		}
		if end == -1 {
			continue
		}
		// 表选项部分: ')' 之后到 ';' 之间
		optsEnd := strings.Index(content[end:], ";")
		opts := ""
		if optsEnd > 0 {
			opts = content[end+1 : end+optsEnd]
		}
		body := content[parenStart+1 : end]

		t := parseTableBody(tableName, body, opts)
		if t != nil {
			tables[tableName] = t
		}
	}

	return tables, nil
}

func parseTableBody(name, body, opts string) *Table {
	t := &Table{
		Name:    name,
		Columns: make(map[string]*Column),
		Indexes: make(map[string]*Index),
	}
	// 解析表选项
	t.Engine = extractOpt(opts, "ENGINE")
	t.Charset = extractOpt(opts, "CHARSET")
	t.Collate = extractOpt(opts, "COLLATE")

	// 按逗号分割(但要忽略括号内的逗号)
	parts := splitTopLevel(body)
	pos := 0
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		upper := strings.ToUpper(part)
		switch {
		case strings.HasPrefix(upper, "PRIMARY KEY"):
			cols := parseIndexColumns(part)
			t.Indexes["PRIMARY"] = &Index{Name: "PRIMARY", Columns: cols, IsPrimary: true, IsUnique: true}
		case strings.HasPrefix(upper, "UNIQUE KEY"), strings.HasPrefix(upper, "UNIQUE INDEX"):
			idxName, cols := parseNamedIndex(part)
			if idxName != "" {
				t.Indexes[idxName] = &Index{Name: idxName, Columns: cols, IsUnique: true}
			}
		case strings.HasPrefix(upper, "KEY"), strings.HasPrefix(upper, "INDEX"):
			idxName, cols := parseNamedIndex(part)
			if idxName != "" {
				t.Indexes[idxName] = &Index{Name: idxName, Columns: cols}
			}
		case strings.HasPrefix(upper, "FULLTEXT"):
			idxName, cols := parseNamedIndex(part)
			if idxName != "" {
				t.Indexes[idxName] = &Index{Name: idxName, Columns: cols, Type: "FULLTEXT"}
			}
		case strings.HasPrefix(upper, "CONSTRAINT"):
			// 外键约束, 忽略(本工具暂不处理)
		default:
			col := parseColumnDef(part)
			if col != nil {
				pos++
				col.Position = pos
				t.Columns[col.Name] = col
			}
		}
	}
	return t
}

func extractOpt(opts, key string) string {
	re := regexp.MustCompile(`(?i)\b` + key + `=(\w+)`)
	m := re.FindStringSubmatch(opts)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

// splitTopLevel 按顶层逗号分割(忽略括号内的逗号)
func splitTopLevel(s string) []string {
	var result []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				result = append(result, s[start:i])
				start = i + 1
			}
		}
	}
	if start < len(s) {
		result = append(result, s[start:])
	}
	return result
}

func parseIndexColumns(s string) []string {
	open := strings.Index(s, "(")
	close := strings.LastIndex(s, ")")
	if open < 0 || close < 0 {
		return nil
	}
	inner := s[open+1 : close]
	parts := strings.Split(inner, ",")
	var cols []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, "`")
		// 去掉可能的 (N) 长度前缀, 如 `col`(10)
		p = regexp.MustCompile(`\(\d+\)`).ReplaceAllString(p, "")
		if p != "" {
			cols = append(cols, p)
		}
	}
	return cols
}

func parseNamedIndex(s string) (string, []string) {
	re := regexp.MustCompile(`(?i)^(UNIQUE\s+KEY|UNIQUE\s+INDEX|KEY|INDEX|FULLTEXT\s+(?:KEY|INDEX)?)\s+\x60?(\w+)\x60?\s*\((.*)\)`)
	m := re.FindStringSubmatch(s)
	if len(m) < 3 {
		return "", nil
	}
	name := m[2]
	inner := m[3]
	var cols []string
	for _, p := range strings.Split(inner, ",") {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, "`")
		p = regexp.MustCompile(`\(\d+\)`).ReplaceAllString(p, "")
		if p != "" {
			cols = append(cols, p)
		}
	}
	return name, cols
}

var reColumnDef = regexp.MustCompile(`^\x60?(\w+)\x60?\s+(.*)$`)

func parseColumnDef(s string) *Column {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	m := reColumnDef.FindStringSubmatch(s)
	if len(m) < 3 {
		return nil
	}
	name := m[1]
	rest := m[2]
	col := &Column{Name: name, Definition: rest}
	// 提取类型(到第一个空格或括号)
	typeEnd := strings.IndexAny(rest, " (,")
	if typeEnd > 0 {
		col.Type = rest[:typeEnd]
	} else {
		col.Type = rest
	}
	upper := strings.ToUpper(rest)
	if strings.Contains(upper, "NOT NULL") {
		col.Null = "NO"
	} else if strings.Contains(upper, "NULL") {
		col.Null = "YES"
	}
	if strings.Contains(upper, "AUTO_INCREMENT") {
		col.Extra = "auto_increment"
	}
	return col
}

// ============================================================
// 对比差异并生成 SQL
// ============================================================

func generateDiffSQL(local, file map[string]*Table, refName, fileName string) []string {
	var sqls []string

	// 1. 本地有但文件没有的表 -> CREATE TABLE
	var missingTables []string
	for name := range local {
		if _, exists := file[name]; !exists {
			missingTables = append(missingTables, name)
		}
	}
	sort.Strings(missingTables)
	for _, name := range missingTables {
		t := local[name]
		stmt := buildCreateTable(t)
		sqls = append(sqls, fmt.Sprintf("-- [新增表] %s 在 %s 中不存在\n%s", name, fileName, stmt))
	}

	// 2. 逐表对比字段和索引
	var tableNames []string
	for name := range local {
		if _, exists := file[name]; exists {
			tableNames = append(tableNames, name)
		}
	}
	sort.Strings(tableNames)

	for _, name := range tableNames {
		lt := local[name]
		ft := file[name]
		var alterParts []string

		// 2a. 新增字段(本地有,文件没有)
		var newCols []string
		for colName := range lt.Columns {
			if _, exists := ft.Columns[colName]; !exists {
				newCols = append(newCols, colName)
			}
		}
		sort.Strings(newCols)
		for _, colName := range newCols {
			c := lt.Columns[colName]
			after := computeAfter(colName, lt)
			alterParts = append(alterParts,
				fmt.Sprintf("  ADD COLUMN `%s` %s%s", c.Name, rebuildColumnDef(c), after))
		}

		// 2b. 字段类型/定义变更(同名但定义不同)
		var commonCols []string
		for colName := range lt.Columns {
			if _, exists := ft.Columns[colName]; exists {
				commonCols = append(commonCols, colName)
			}
		}
		sort.Strings(commonCols)
		for _, colName := range commonCols {
			lc := lt.Columns[colName]
			fc := ft.Columns[colName]
			if !columnEqual(lc, fc) {
				alterParts = append(alterParts,
					fmt.Sprintf("  MODIFY COLUMN `%s` %s", lc.Name, rebuildColumnDef(lc)))
			}
		}

		// 2c. 新增索引(本地有,文件没有)
		var newIdx []string
		for idxName := range lt.Indexes {
			if _, exists := ft.Indexes[idxName]; !exists {
				newIdx = append(newIdx, idxName)
			}
		}
		sort.Strings(newIdx)
		for _, idxName := range newIdx {
			alterParts = append(alterParts, "  ADD "+buildIndexDef(lt.Indexes[idxName]))
		}

		// 2d. 索引变更(同名但列不同)
		var commonIdx []string
		for idxName := range lt.Indexes {
			if _, exists := ft.Indexes[idxName]; exists {
				commonIdx = append(commonIdx, idxName)
			}
		}
		sort.Strings(commonIdx)
		for _, idxName := range commonIdx {
			li := lt.Indexes[idxName]
			fi := ft.Indexes[idxName]
			if idxName == "PRIMARY" {
				continue // 主键变更风险高,只输出警告
			}
			if !sliceEqual(li.Columns, fi.Columns) {
				alterParts = append(alterParts,
					fmt.Sprintf("  DROP INDEX `%s`,\n  ADD %s", idxName, buildIndexDef(li)))
			}
		}

		if len(alterParts) > 0 {
			stmt := fmt.Sprintf("ALTER TABLE `%s`\n%s;", name, strings.Join(alterParts, ",\n"))
			sqls = append(sqls, fmt.Sprintf("-- [变更表] %s\n%s", name, stmt))
		}
	}

	return sqls
}

func computeAfter(colName string, t *Table) string {
	// 找该字段在本地表中的前一个字段
	type entry struct {
		name string
		pos  int
	}
	var sorted []entry
	for n, c := range t.Columns {
		sorted = append(sorted, entry{n, c.Position})
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].pos < sorted[j].pos })
	for i, e := range sorted {
		if e.name == colName {
			if i == 0 {
				return " FIRST"
			}
			return " AFTER `" + sorted[i-1].name + "`"
		}
	}
	return ""
}

func columnEqual(a, b *Column) bool {
	// 规范化类型比较(忽略大小写和空格差异)
	if !typeEqual(a.Type, b.Type) {
		return false
	}
	if normalizeNull(a.Null) != normalizeNull(b.Null) {
		return false
	}
	return true
}

func typeEqual(a, b string) bool {
	a = strings.ToLower(strings.TrimSpace(a))
	b = strings.ToLower(strings.TrimSpace(b))
	// 规范化常见等价写法
	a = strings.ReplaceAll(a, "  ", " ")
	b = strings.ReplaceAll(b, "  ", " ")
	return a == b
}

func normalizeNull(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return "YES"
	}
	return s
}

func rebuildColumnDef(c *Column) string {
	return c.Definition
}

func buildIndexDef(idx *Index) string {
	quoted := make([]string, len(idx.Columns))
	for i, c := range idx.Columns {
		quoted[i] = "`" + c + "`"
	}
	cols := strings.Join(quoted, ", ")
	if idx.IsPrimary {
		return "PRIMARY KEY (" + cols + ")"
	}
	prefix := "KEY"
	if idx.IsUnique {
		prefix = "UNIQUE KEY"
	}
	if idx.Type == "FULLTEXT" {
		prefix = "FULLTEXT KEY"
	}
	return fmt.Sprintf("%s `%s` (%s)", prefix, idx.Name, cols)
}

func buildCreateTable(t *Table) string {
	var lines []string

	// 列定义(按 position 排序)
	type entry struct {
		name string
		pos  int
	}
	var sorted []entry
	for n, c := range t.Columns {
		sorted = append(sorted, entry{n, c.Position})
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].pos < sorted[j].pos })
	for _, e := range sorted {
		lines = append(lines, "  `"+e.name+"` "+t.Columns[e.name].Definition)
	}

	// 索引
	var idxNames []string
	for n := range t.Indexes {
		idxNames = append(idxNames, n)
	}
	sort.Strings(idxNames)
	// 保证 PRIMARY KEY 放在第一位
	for i, n := range idxNames {
		if n == "PRIMARY" && i != 0 {
			idxNames[0], idxNames[i] = idxNames[i], idxNames[0]
			break
		}
	}
	for _, n := range idxNames {
		lines = append(lines, "  "+buildIndexDef(t.Indexes[n]))
	}

	var opts []string
	if t.Engine != "" {
		opts = append(opts, "ENGINE="+t.Engine)
	}
	opts = append(opts, "DEFAULT CHARSET=utf8mb4")

	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS `%s` (\n%s\n) %s;", t.Name,
		strings.Join(lines, ",\n"), strings.Join(opts, " "))
}

// ============================================================
// 写输出文件
// ============================================================

func writeOutput(path string, sqls []string, local, file map[string]*Table) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()

	now := time.Now().Format("2006-01-02 15:04:05")
	fmt.Fprintf(w, "-- ============================================\n")
	fmt.Fprintf(w, "-- 数据库结构同步变更文件\n")
	fmt.Fprintf(w, "-- 生成时间: %s\n", now)
	fmt.Fprintf(w, "-- 源(最新结构): 本地 kaoshi 数据库\n")
	fmt.Fprintf(w, "-- 目标(待同步): schema.sql (服务器)\n")
	fmt.Fprintf(w, "-- 说明: 执行此文件可将服务器数据库结构同步到最新\n")
	fmt.Fprintf(w, "-- ⚠️  执行前请先备份数据库\n")
	fmt.Fprintf(w, "-- ============================================\n\n")

	if len(sqls) == 0 {
		fmt.Fprintf(w, "-- 结构完全一致, 无需变更\n")
		return nil
	}

	// 统计报告
	var newTables, modifiedTables int
	for _, s := range sqls {
		if strings.Contains(s, "[新增表]") {
			newTables++
		} else if strings.Contains(s, "[变更表]") {
			modifiedTables++
		}
	}
	fmt.Fprintf(w, "-- 变更摘要: 新增表 %d 个, 修改表 %d 个\n\n", newTables, modifiedTables)

	for _, s := range sqls {
		fmt.Fprintf(w, "%s\n\n", s)
	}

	return nil
}

// ============================================================
// 辅助函数
// ============================================================

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func printUsage() {
	fmt.Println(`Schema Diff Tool - 对比本地数据库与 schema.sql 的结构差异

用法:
  go run . [选项]

选项:
  -f, --file <path>     schema.sql 路径 (默认: ../../schema.sql)
  -o, --output <path>   输出 SQL 文件 (默认: schema_diff_<时间戳>.sql)
  -d, --database <name> 本地数据库名 (默认: kaoshi)
  -h, --help            显示帮助

配置:
  从 backend/.env 读取 DB_HOST/DB_PORT/DB_USER/DB_PASS/DB_NAME

示例:
  go run .
  go run . -f ../../schema.sql -o sync.sql`)
}
