package engine

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestJSONValueRendersWhatJSONCannot(t *testing.T) {
	typeMap := pgtype.NewMap()
	id := [16]byte{0x12, 0x34, 0x56, 0x78, 0x9a, 0xbc, 0xde, 0xf0, 0x12, 0x34, 0x56, 0x78, 0x9a, 0xbc, 0xde, 0xf0}
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		oid   uint32
		value any
		want  string
	}{
		{"uuid", pgtype.UUIDOID, id, `"12345678-9abc-def0-1234-56789abcdef0"`},
		{"uuid array", pgtype.UUIDArrayOID, []any{id, nil}, `["12345678-9abc-def0-1234-56789abcdef0",null]`},
		{"interval", pgtype.IntervalOID, pgtype.Interval{Days: 1, Microseconds: 3_600_000_000, Valid: true}, `"1 day 01:00:00"`},
		{"bytea", pgtype.ByteaOID, []byte{0xde, 0xad}, `"\\xdead"`},
		{"int", pgtype.Int8OID, int64(42), `42`},
		{"int array", pgtype.Int4ArrayOID, []any{int32(1), int32(2)}, `[1,2]`},
		{"text", pgtype.TextOID, "hello", `"hello"`},
		{"bool", pgtype.BoolOID, true, `true`},
		{"null", pgtype.UUIDOID, nil, `null`},
		{"timestamptz", pgtype.TimestamptzOID, at, `"2026-11-22T10:00:00Z"`},
		{"jsonb array", pgtype.JSONBOID, []any{"a", float64(1)}, `["a",1]`},
		{"jsonb object", pgtype.JSONBOID, map[string]any{"k": "v"}, `{"k":"v"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := json.Marshal(jsonValue(typeMap, c.oid, c.value))
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(got) != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}
