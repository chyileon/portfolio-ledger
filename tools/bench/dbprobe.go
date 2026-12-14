package main

import (
	"database/sql"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

type tc struct {
	name string
	q    string
	mode int // 0=int, 1=two-string, 2=three
}

func main() {
	path := "/root/work/db/portfolio.db"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		panic(err)
	}
	db.SetMaxOpenConns(4)
	defer db.Close()

	cases := []tc{
		{"[旧] COUNT+COUNT(DIST+MIN/MAX 一条", "SELECT COUNT(*),COUNT(DISTINCT code),MIN(date),MAX(date) FROM quotes_daily", 2},
		{"[旧] MIN/MAX 单独", "SELECT MIN(date),MAX(date) FROM quotes_daily", 1},
		{"[旧] COUNT(DISTINCT code) 单独", "SELECT COUNT(DISTINCT code) FROM quotes_daily", 0},
		{"[新] COUNT(*) 单独", "SELECT COUNT(*) FROM quotes_daily", 0},
		{"[新] MIN/MAX 子查询", "SELECT (SELECT date FROM quotes_daily ORDER BY date ASC LIMIT 1),(SELECT date FROM quotes_daily ORDER BY date DESC LIMIT 1)", 1},
		{"[新] COUNT(DISTINCT) 子查询", "SELECT COUNT(*) FROM (SELECT DISTINCT code FROM quotes_daily)", 0},
		{"[新] 完整 stats 查询", "SELECT COUNT(*),(SELECT COUNT(*) FROM (SELECT DISTINCT code FROM quotes_daily)),(SELECT date FROM quotes_daily ORDER BY date ASC LIMIT 1),(SELECT date FROM quotes_daily ORDER BY date DESC LIMIT 1) FROM quotes_daily", 2},
	}

	for _, c := range cases {
		run := func() error {
			r := db.QueryRow(c.q)
			switch c.mode {
			case 0:
				var n int
				return r.Scan(&n)
			case 1:
				var a, b string
				return r.Scan(&a, &b)
			default:
				var n, m int
				var a, b string
				return r.Scan(&n, &m, &a, &b)
			}
		}
		if err := run(); err != nil {
			fmt.Printf("%-34s ERR %v\n", c.name, err)
			continue
		}
		const N = 30
		start := time.Now()
		for i := 0; i < N; i++ {
			if err := run(); err != nil {
				fmt.Println("err", err)
				break
			}
		}
		d := time.Since(start) / N
		fmt.Printf("%-34s %v\n", c.name, d.Round(time.Microsecond))
	}
}
