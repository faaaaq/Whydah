package migrations

import (
	"strconv"
	"strings"
)

// Dialect identifies the SQL engine used by a migration run.
type Dialect string

// Supported dialects.
const (
	DialectSQLite   Dialect = "sqlite"
	DialectPostgres Dialect = "postgres"
)

// DialectFromDriverName maps a database/sql driver name to a dialect.
func DialectFromDriverName(driverName string) Dialect {
	switch strings.ToLower(driverName) {
	case "postgres", "pgx", "pgx/v5":
		return DialectPostgres
	default:
		return DialectSQLite
	}
}

// bindPlaceholders rewrites `?` placeholders into PostgreSQL `$n` placeholders.
// SQLite placeholders are left untouched. Question marks inside single-quoted
// string literals are preserved, matching the Node runner's toPgParams.
func bindPlaceholders(sql string, dialect Dialect) string {
	if dialect != DialectPostgres {
		return sql
	}
	var out strings.Builder
	var index int
	inString := false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inString {
			out.WriteByte(c)
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					out.WriteByte(sql[i+1])
					i++
					continue
				}
				inString = false
			}
			continue
		}
		switch c {
		case '\'':
			inString = true
			out.WriteByte(c)
		case '?':
			index++
			out.WriteString("$")
			out.WriteString(itoa(index))
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
