// q 是一个临时的只读查询工具：复用工作台保存的加密数据库连接，
// 把 SQL 结果以 TSV 打到标准输出，方便在命令行里反复核对数据。
//
//	go run ./cmd/q "select 1"
//	go run ./cmd/q -f query.sql
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
)

func main() {
	sqlFlag := flag.String("f", "", "从文件读取 SQL")
	flag.Parse()

	var query string
	if *sqlFlag != "" {
		raw, err := os.ReadFile(*sqlFlag)
		if err != nil {
			fmt.Println("读取 SQL 失败：", err)
			os.Exit(1)
		}
		query = string(raw)
	} else if flag.NArg() > 0 {
		query = strings.Join(flag.Args(), " ")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		fmt.Println("用法：q [-f file.sql] \"select ...\"")
		os.Exit(1)
	}

	var ap model.APIParams
	if dsn := strings.TrimSpace(os.Getenv("MES_DSN")); dsn != "" {
		ap = model.APIParams{DSN: dsn, Database: "smom"}
	} else {
		if err := creds.AutoUnlock(); err != nil {
			fmt.Println("连接信息解密失败：", err)
			os.Exit(1)
		}
		creds.FillCreds(&ap)
	}
	conn, _, _, release, err := dbx.DialAndConnect(ap)
	if err != nil {
		fmt.Println("连接数据库失败：", dbx.FriendlyErr(err))
		os.Exit(1)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := conn.Exec(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY"); err != nil {
		fmt.Println("设置只读失败：", err)
		os.Exit(1)
	}

	rows, err := conn.Query(ctx, query)
	if err != nil {
		fmt.Println("查询失败：", err)
		os.Exit(1)
	}
	defer rows.Close()

	fields := rows.FieldDescriptions()
	heads := make([]string, len(fields))
	for i, f := range fields {
		heads[i] = string(f.Name)
	}
	fmt.Println(strings.Join(heads, "\t"))
	n := 0
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			fmt.Println("读取行失败：", err)
			os.Exit(1)
		}
		cells := make([]string, len(values))
		for i, v := range values {
			if v == nil {
				cells[i] = ""
			} else {
				cells[i] = strings.TrimSpace(fmt.Sprint(v))
			}
		}
		fmt.Println(strings.Join(cells, "\t"))
		n++
	}
	if err := rows.Err(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Println("遍历失败：", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "-- %d rows\n", n)
}
