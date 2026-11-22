package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrReadOnly is a write the read-only transaction refused. The message the
// driver answers with, and this error, both reach the client.
var ErrReadOnly = errors.New("engine: the read-only transaction refused a write")

// ErrTooManyRows is an answer over MaxQueryRows.
var ErrTooManyRows = fmt.Errorf("engine: the answer is over %d rows", MaxQueryRows)

// StatementTimeout bounds one query the API runs for a client, so one runaway
// statement cannot hold a connection of the platform.
const StatementTimeout = 30 * time.Second

// MaxQueryRows bounds the answer of one query, so a big select cannot fill the
// API's memory or the client's context window.
const MaxQueryRows = 1000

// QueryResult is a query's answer: the column names and the rows, each row's
// values in column order and ready for encoding/json.
type QueryResult struct {
	Columns []string
	Rows    [][]any
}

// Query runs SQL on the project's database as postgres, the role a project
// owner gets on the hosted platform, in a transaction the caller can make read
// only. parameters are bound through the driver, never spliced into the text.
func (e *Engine) Query(ctx context.Context, ref string, query string, parameters []any, readOnly bool) (QueryResult, error) {
	if err := ValidateRef(ref); err != nil {
		return QueryResult{}, err
	}
	if strings.TrimSpace(query) == "" {
		return QueryResult{}, fmt.Errorf("engine: the query is empty")
	}

	password, err := e.databasePassword(ctx, ref)
	if err != nil {
		return QueryResult{}, err
	}
	conn, err := pgx.Connect(ctx, e.ownerURL(ref, password))
	if err != nil {
		return QueryResult{}, fmt.Errorf("engine: connect to the database of %s: %w", ref, describeSecretError(err))
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	ctx, cancel := context.WithTimeout(ctx, StatementTimeout)
	defer cancel()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return QueryResult{}, fmt.Errorf("engine: begin a transaction in %s: %w", ref, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if readOnly {
		// A read-only transaction refuses every write, whatever the statement
		// looks like: the server decides, not a guess at the text.
		if _, err := tx.Exec(ctx, "set transaction read only"); err != nil {
			return QueryResult{}, fmt.Errorf("engine: make the transaction of %s read only: %w", ref, err)
		}
	}

	rows, err := tx.Query(ctx, query, parameters...)
	if err != nil {
		// A write inside a read-only transaction is the driver's own error; the
		// text of it is the message the client should see.
		if readOnly && isWriteInReadOnly(err) {
			return QueryResult{}, ErrReadOnly
		}
		return QueryResult{}, fmt.Errorf("engine: run the query in %s: %w", ref, err)
	}
	result, err := readRows(rows)
	rows.Close()
	if err != nil {
		return QueryResult{}, err
	}
	if err := rows.Err(); err != nil {
		return QueryResult{}, fmt.Errorf("engine: read the answer in %s: %w", ref, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return QueryResult{}, fmt.Errorf("engine: commit in %s: %w", ref, err)
	}
	return result, nil
}

// readRows collects the answer up to MaxQueryRows, with the column names.
func readRows(rows pgx.Rows) (QueryResult, error) {
	fields := rows.FieldDescriptions()
	columns := make([]string, len(fields))
	for i, field := range fields {
		columns[i] = field.Name
	}
	typeMap := rows.Conn().TypeMap()
	result := QueryResult{Columns: columns}
	for rows.Next() {
		if len(result.Rows) >= MaxQueryRows {
			return QueryResult{}, ErrTooManyRows
		}
		values, err := rows.Values()
		if err != nil {
			return QueryResult{}, fmt.Errorf("engine: read a row: %w", err)
		}
		for i, value := range values {
			values[i] = jsonValue(typeMap, fields[i].DataTypeOID, value)
		}
		result.Rows = append(result.Rows, values)
	}
	return result, nil
}

// jsonValue keeps what encoding/json writes well and turns anything else (a
// uuid is [16]byte) into the text Postgres prints for it, array by element.
func jsonValue(typeMap *pgtype.Map, oid uint32, value any) any {
	if oid == pgtype.JSONOID || oid == pgtype.JSONBOID {
		return value
	}
	switch v := value.(type) {
	case nil, bool, string, time.Time, pgtype.Numeric,
		int8, int16, int32, int64, int, uint8, uint16, uint32, uint64, float32, float64:
		return v
	case []any:
		if t, ok := typeMap.TypeForOID(oid); ok {
			if array, ok := t.Codec.(*pgtype.ArrayCodec); ok {
				elements := make([]any, len(v))
				for i, element := range v {
					elements[i] = jsonValue(typeMap, array.ElementType.OID, element)
				}
				return elements
			}
		}
	}
	text, err := typeMap.Encode(oid, pgtype.TextFormatCode, value, nil)
	if err != nil || text == nil {
		return fmt.Sprint(value)
	}
	return string(text)
}

// isWriteInReadOnly is Postgres error 25006, read_only_sql_transaction.
func isWriteInReadOnly(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "25006"
}

// isUndefinedTable is Postgres error 42P01, undefined_table.
func isUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

// Migrations lists the project's migration history, the table the CLI's
// db push writes, oldest first. A project with no history yet has none,
// which is not an error.
func (e *Engine) Migrations(ctx context.Context, ref string) ([]Migration, error) {
	result, err := e.Query(ctx, ref,
		`select version, name from supabase_migrations.schema_migrations order by version`, nil, true)
	if err != nil && isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	migrations := make([]Migration, 0, len(result.Rows))
	for _, row := range result.Rows {
		migration := Migration{Version: asString(row[0])}
		if len(row) > 1 {
			migration.Name = asString(row[1])
		}
		migrations = append(migrations, migration)
	}
	return migrations, nil
}

// Migration is one row of the CLI's migration history.
type Migration struct {
	Version string
	Name    string
}

// migrationsSchema is the schema of the CLI's own history table, which
// db push, migration list and migration repair read and write.
const migrationsSchema = `create schema if not exists supabase_migrations`

// ApplyMigration runs the migration's SQL and records it in the same history
// the CLI reads and writes, in one transaction: a failed statement leaves the
// history and the schema untouched.
func (e *Engine) ApplyMigration(ctx context.Context, ref, name, query string) (Migration, error) {
	if err := ValidateRef(ref); err != nil {
		return Migration{}, err
	}

	password, err := e.databasePassword(ctx, ref)
	if err != nil {
		return Migration{}, err
	}
	conn, err := pgx.Connect(ctx, e.ownerURL(ref, password))
	if err != nil {
		return Migration{}, fmt.Errorf("engine: connect to the database of %s: %w", ref, describeSecretError(err))
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	ctx, cancel := context.WithTimeout(ctx, StatementTimeout)
	defer cancel()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return Migration{}, fmt.Errorf("engine: begin a transaction in %s: %w", ref, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// The version is the timestamp the hosted platform's apply_migration uses,
	// which is also what a CLI migration file starts with.
	version := time.Now().UTC().Format("20060102150405")

	if _, err := tx.Exec(ctx, migrationsSchema); err != nil {
		return Migration{}, fmt.Errorf("engine: ensure the migrations schema in %s: %w", ref, err)
	}
	if _, err := tx.Exec(ctx,
		`create table if not exists supabase_migrations.schema_migrations (
		   version text not null primary key,
		   name text
		 )`); err != nil {
		return Migration{}, fmt.Errorf("engine: ensure the migrations table in %s: %w", ref, err)
	}
	if _, err := tx.Exec(ctx, query); err != nil {
		return Migration{}, fmt.Errorf("engine: run the migration in %s: %w", ref, err)
	}
	if _, err := tx.Exec(ctx,
		`insert into supabase_migrations.schema_migrations (version, name) values ($1, $2)`,
		version, cleanMigrationName(name)); err != nil {
		return Migration{}, fmt.Errorf("engine: record the migration in the history of %s: %w", ref, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Migration{}, fmt.Errorf("engine: commit the migration in %s: %w", ref, err)
	}
	return Migration{Version: version, Name: cleanMigrationName(name)}, nil
}

// cleanMigrationName is the statements part of a migration file name: the
// hosted platform strips the version and keeps what follows, so the CLI and
// the platform record the same name for the same migration.
func cleanMigrationName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".sql")
	return name
}

// asString renders a value of the history table, which is text or null.
func asString(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}
