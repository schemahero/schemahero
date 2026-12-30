package mysql

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/schemahero/schemahero/pkg/database/types"
	"github.com/schemahero/schemahero/pkg/plantiming"
)

type metadataPlan struct {
	charsets map[string]string
	groups   map[string][]string
	current  *metadataBatch
}

type metadataBatch struct {
	timings    *plantiming.Recorder
	tableCount int
	db         *sql.DB
	args       []any
	filter     string
	tables     map[string]*tableMetadata
	detailed   bool
}

type tableMetadata struct {
	charset, collation                 string
	databaseCharset, databaseCollation string
	columns                            []columnMetadata
	primaryKey                         *types.KeyConstraint
	indexes                            []*types.Index
	foreignKeys                        []*types.ForeignKey
}

type columnMetadata struct {
	name, nullable, extra, dataType  string
	defaultValue, charset, collation sql.NullString
	maxLength                        sql.NullInt64
}

// SetPlanTables groups the requested tables in plan order. Keep only the
// current batch in memory and never cache metadata on ordinary connections.
func (m *MysqlConnection) SetPlanTables(names []string) {
	m.plan = &metadataPlan{groups: make(map[string][]string)}
	for group := range slices.Chunk(names, 100) {
		for _, name := range group {
			m.plan.groups[name] = group
		}
	}
}

// Seed-only and drop plans need only the table lookup. Fetch the rest once
// the first existing table in the batch needs a schema comparison.
func (m *MysqlConnection) tableMetadata(name string, details bool) (*tableMetadata, error) {
	var batch *metadataBatch
	names := []string{name}
	if m.plan != nil {
		if group := m.plan.groups[name]; len(group) > 0 {
			names = group
		}
		if current := m.plan.current; current != nil {
			if _, ok := current.tables[name]; ok {
				batch = current
			}
		}
	}
	if batch == nil {
		var err error
		batch, err = m.readTables(names)
		if err != nil {
			return nil, err
		}
		if m.plan != nil {
			m.plan.current = batch
		}
	}
	table := batch.tables[name]
	if table == nil || !details {
		return table, nil
	}
	if !batch.detailed {
		if err := batch.readDetails(); err != nil {
			// Never reuse a partial snapshot.
			if m.plan != nil {
				m.plan.current = nil
			}
			return nil, err
		}
		batch.detailed = true
	}
	if len(table.columns) == 0 {
		return nil, fmt.Errorf("no columns returned for table %q", name)
	}
	return table, nil
}

// Each result set must close before the next query on the single connection.
func (b *metadataBatch) read(category, query string, scan func(*sql.Rows) error) error {
	defer b.timings.Start("mysql.metadata."+category, b.tableCount)()
	rows, err := b.db.Query(query, b.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (m *MysqlConnection) readTables(names []string) (*metadataBatch, error) {
	b := &metadataBatch{
		db:         m.db,
		timings:    m.timings,
		tableCount: len(names),
		args:       []any{m.databaseName},
		filter:     " WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME IN (" + strings.Repeat("?,", len(names)-1) + "?)",
		tables:     make(map[string]*tableMetadata, len(names)),
	}
	for _, name := range names {
		b.args = append(b.args, name)
		b.tables[name] = nil
	}

	var lowerCase int
	err := b.read("tables", `SELECT t.TABLE_NAME, t.TABLE_COLLATION, c.CHARACTER_SET_NAME,
		s.DEFAULT_CHARACTER_SET_NAME, s.DEFAULT_COLLATION_NAME, @@lower_case_table_names
		FROM information_schema.TABLES t
		JOIN information_schema.SCHEMATA s ON s.SCHEMA_NAME = t.TABLE_SCHEMA
		LEFT JOIN information_schema.COLLATIONS c ON c.COLLATION_NAME = t.TABLE_COLLATION`+b.filter, func(rows *sql.Rows) error {
		var name string
		var table tableMetadata
		if err := rows.Scan(&name, &table.collation, &table.charset, &table.databaseCharset, &table.databaseCollation, &lowerCase); err != nil {
			return err
		}
		b.tables[name] = &table
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read table settings: %w", err)
	}
	// Keep the server's spelling for result rows and alias requested names
	// only on servers with case-insensitive table lookup.
	if lowerCase != 0 {
		for _, name := range names {
			if b.tables[name] == nil {
				for key, table := range b.tables {
					if table != nil && strings.EqualFold(key, name) {
						b.tables[name] = table
						break
					}
				}
			}
		}
	}
	return b, nil
}

func (b *metadataBatch) readDetails() error {
	err := b.read("columns", `SELECT t.TABLE_NAME, t.COLUMN_NAME, t.COLUMN_DEFAULT, t.IS_NULLABLE,
		t.EXTRA, t.COLUMN_TYPE, t.CHARACTER_MAXIMUM_LENGTH, t.CHARACTER_SET_NAME, t.COLLATION_NAME
		FROM information_schema.COLUMNS t`+b.filter+`
		ORDER BY t.TABLE_NAME, t.ORDINAL_POSITION`, func(rows *sql.Rows) error {
		var name string
		var col columnMetadata
		if err := rows.Scan(&name, &col.name, &col.defaultValue, &col.nullable, &col.extra, &col.dataType, &col.maxLength, &col.charset, &col.collation); err != nil {
			return err
		}
		if table := b.tables[name]; table != nil {
			table.columns = append(table.columns, col)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read columns: %w", err)
	}

	err = b.read("foreign_keys", `SELECT t.TABLE_NAME, t.CONSTRAINT_NAME, t.COLUMN_NAME,
		t.REFERENCED_TABLE_NAME, t.REFERENCED_COLUMN_NAME, rc.DELETE_RULE
		FROM information_schema.KEY_COLUMN_USAGE t
		JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
		  ON rc.CONSTRAINT_SCHEMA = t.CONSTRAINT_SCHEMA AND rc.TABLE_NAME = t.TABLE_NAME
		  AND rc.CONSTRAINT_NAME = t.CONSTRAINT_NAME`+b.filter+`
		ORDER BY t.TABLE_NAME, t.CONSTRAINT_NAME, t.ORDINAL_POSITION`, func(rows *sql.Rows) error {
		var name, constraint, child, parentTable, parent, rule string
		if err := rows.Scan(&name, &constraint, &child, &parentTable, &parent, &rule); err != nil {
			return err
		}
		table := b.tables[name]
		if table == nil {
			return nil
		}
		keys := table.foreignKeys
		if len(keys) == 0 || keys[len(keys)-1].Name != constraint {
			keys = append(keys, &types.ForeignKey{Name: constraint, ParentTable: parentTable, OnDelete: rule})
			table.foreignKeys = keys
		}
		key := keys[len(keys)-1]
		key.ChildColumns = append(key.ChildColumns, child)
		key.ParentColumns = append(key.ParentColumns, parent)
		return nil
	})
	if err != nil {
		return fmt.Errorf("read foreign keys: %w", err)
	}

	err = b.read("indexes", `SELECT t.TABLE_NAME, t.INDEX_NAME, t.NON_UNIQUE, t.COLUMN_NAME
		FROM information_schema.STATISTICS t`+b.filter+`
		ORDER BY t.TABLE_NAME, t.INDEX_NAME, t.SEQ_IN_INDEX`, func(rows *sql.Rows) error {
		var name, indexName, column string
		var nonUnique bool
		if err := rows.Scan(&name, &indexName, &nonUnique, &column); err != nil {
			return err
		}
		table := b.tables[name]
		if table == nil {
			return nil
		}
		if indexName == "PRIMARY" {
			if table.primaryKey == nil {
				table.primaryKey = &types.KeyConstraint{Name: indexName, IsPrimary: true}
			}
			table.primaryKey.Columns = append(table.primaryKey.Columns, column)
			return nil
		}
		// MySQL creates supporting indexes for foreign keys.
		for _, key := range table.foreignKeys {
			if key.Name == indexName {
				return nil
			}
		}
		indexes := table.indexes
		if len(indexes) == 0 || indexes[len(indexes)-1].Name != indexName {
			indexes = append(indexes, &types.Index{Name: indexName, IsUnique: !nonUnique})
			table.indexes = indexes
		}
		index := indexes[len(indexes)-1]
		index.Columns = append(index.Columns, column)
		return nil
	})
	if err != nil {
		return fmt.Errorf("read indexes: %w", err)
	}
	return nil
}

// Only specs with an explicit collation and no charset need this lookup.
func (m *MysqlConnection) collationCharsets() (map[string]string, error) {
	if m.plan != nil && m.plan.charsets != nil {
		return m.plan.charsets, nil
	}
	defer m.timings.Start("mysql.metadata.collations", 0)()
	rows, err := m.db.Query("SELECT COLLATION_NAME, CHARACTER_SET_NAME FROM information_schema.COLLATIONS WHERE CHARACTER_SET_NAME IS NOT NULL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	charsets := make(map[string]string)
	for rows.Next() {
		var name, charset string
		if err := rows.Scan(&name, &charset); err != nil {
			return nil, err
		}
		charsets[strings.ToLower(name)] = charset
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if m.plan != nil {
		m.plan.charsets = charsets
	}
	return charsets, nil
}
