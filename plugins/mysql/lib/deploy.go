package mysql

import (
	"context"
	"fmt"
	"strings"

	"github.com/pkg/errors"
	schemasv1alpha4 "github.com/schemahero/schemahero/pkg/apis/schemas/v1alpha4"
	"github.com/schemahero/schemahero/pkg/database/types"
)

func PlanMysqlView(uri string, viewName string, mysqlViewSchema *schemasv1alpha4.NotImplementedViewSchema) ([]string, error) {
	return nil, errors.New("not implemented")
}

// PlanMysqlTableSeedDataOnly generates SQL statements for seed data without a schema definition.
// This function connects to the database to verify the table exists,
// then generates seed data statements.
func PlanMysqlTableSeedDataOnly(uri string, tableName string, seedData *schemasv1alpha4.SeedData) ([]string, error) {
	if seedData == nil {
		return []string{}, nil
	}

	m, err := Connect(uri)
	if err != nil {
		return nil, errors.Wrap(err, "failed to connect to mysql")
	}
	defer m.Close()
	return m.planTableSeedDataOnly(tableName, seedData)
}

func (m *MysqlConnection) planTableSeedDataOnly(tableName string, seedData *schemasv1alpha4.SeedData) ([]string, error) {
	table, err := m.tableMetadata(tableName, false)
	if err != nil {
		return nil, err
	}
	defer m.timings.Start("mysql.diff", 0)()
	if table == nil {
		return nil, errors.Errorf("table %s does not exist, cannot apply seed data without schema", tableName)
	}

	// Generate seed data statements
	seedDataStatements, err := SeedDataStatements(tableName, seedData)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create seed data statements")
	}

	return seedDataStatements, nil
}

func PlanMysqlTable(uri string, tableName string, mysqlTableSchema *schemasv1alpha4.MysqlTableSchema, seedData *schemasv1alpha4.SeedData) ([]string, error) {
	m, err := Connect(uri)
	if err != nil {
		return nil, errors.Wrap(err, "failed to connect to mysql")
	}
	defer m.Close()
	return m.planTable(tableName, mysqlTableSchema, seedData)
}

func (m *MysqlConnection) planTable(tableName string, mysqlTableSchema *schemasv1alpha4.MysqlTableSchema, seedData *schemasv1alpha4.SeedData) ([]string, error) {
	if mysqlTableSchema == nil {
		return nil, errors.New("missing MySQL table schema")
	}
	table, err := m.tableMetadata(tableName, !mysqlTableSchema.IsDeleted)
	if err != nil {
		return nil, err
	}
	defer m.timings.Start("mysql.diff", 0)()
	if table == nil && mysqlTableSchema.IsDeleted {
		return []string{}, nil
	} else if table != nil && mysqlTableSchema.IsDeleted {
		return []string{
			fmt.Sprintf("drop table `%s`", tableName),
		}, nil
	}

	seedDataStatements := []string{}
	if seedData != nil {
		seedDataStatements, err = SeedDataStatements(tableName, seedData)
		if err != nil {
			return nil, errors.Wrap(err, "create seed data statements")
		}
	}

	if table == nil {
		// shortcut to just create it
		queries, err := CreateTableStatements(tableName, mysqlTableSchema)
		if err != nil {
			return nil, errors.Wrap(err, "failed to create table statement")
		}

		return append(queries, seedDataStatements...), nil
	}

	statements := []string{}

	// first, if the table charset or collation changed, add
	var charsets map[string]string
	if mysqlTableSchema.Collation != "" && mysqlTableSchema.DefaultCharset == "" {
		charsets, err = m.collationCharsets()
		if err != nil {
			return nil, err
		}
	}
	charsetAndCollationStatements, err := buildTableCharsetAndCollationStatements(table, charsets, tableName, mysqlTableSchema)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build table charset and collation statements")
	}
	statements = append(statements, charsetAndCollationStatements...)

	// remove primary keys before removing columns
	removeKey, addKey := primaryKeyChanges(table.primaryKey, tableName, mysqlTableSchema)
	statements = append(statements, removeKey...)

	// Drop indexes before columns and recreate them after the keys.
	removeIndexes, addIndexes := indexChanges(table.indexes, tableName, mysqlTableSchema)
	statements = append(statements, removeIndexes...)

	// table needs to be altered?
	columnStatements, err := buildColumnStatements(table, tableName, mysqlTableSchema)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build column statements")
	}
	statements = append(statements, columnStatements...)

	// primary key changes
	statements = append(statements, addKey...)

	// foreign key changes
	foreignKeyStatements := buildForeignKeyStatements(table.foreignKeys, tableName, mysqlTableSchema)
	statements = append(statements, foreignKeyStatements...)

	// add indexes after columns are added
	statements = append(statements, addIndexes...)

	statements = append(statements, seedDataStatements...)

	return statements, nil
}

func DeployMysqlStatements(uri string, statements []string) error {
	m, err := Connect(uri)
	if err != nil {
		return err
	}
	defer m.db.Close()

	// execute
	if err := executeStatements(m, statements); err != nil {
		return err
	}

	return nil
}

func executeStatements(m *MysqlConnection, statements []string) error {
	for _, statement := range statements {
		if statement == "" {
			continue
		}
		fmt.Printf("Executing query %q\n", statement)
		if _, err := m.db.ExecContext(context.Background(), statement); err != nil {
			return err
		}
	}

	return nil
}

// buildTableCharsetAndCollationStatements will return the
// statements needed to modify a TABLE's charset or collation
// (not a column or a database, those are separate)
func buildTableCharsetAndCollationStatements(table *tableMetadata, charsets map[string]string, tableName string, mysqlTableSchema *schemasv1alpha4.MysqlTableSchema) ([]string, error) {
	existingTableCharset, existingTableCollation := table.charset, table.collation
	databaseCharset, databaseCollation := table.databaseCharset, table.databaseCollation

	if mysqlTableSchema.Collation == "" && mysqlTableSchema.DefaultCharset == "" {
		if existingTableCollation == databaseCollation {
			if existingTableCharset == databaseCharset {
				return []string{}, nil
			}
		}
	}

	// fill in defaults where needed
	if mysqlTableSchema.Collation == "" {
		// If charset didn't change, don't change collation. MySQL has it set to the default for the charset already.
		if mysqlTableSchema.DefaultCharset == existingTableCharset {
			return []string{}, nil
		}

		// If default charset is set, but not collation, let the database pick correct collation automatically
		// Char sets that are aliases (like utf8) will not necessarily have a record in information_schema.character_sets,
		// so we can't always look up the correct collation
		if mysqlTableSchema.DefaultCharset == "" {
			mysqlTableSchema.Collation = databaseCollation
			mysqlTableSchema.DefaultCharset = databaseCharset
		}
	} else if mysqlTableSchema.DefaultCharset == "" {
		// here the collation must have been set, but not the charset
		// get the charset associated with the collation
		collationCharset, ok := charsets[strings.ToLower(mysqlTableSchema.Collation)]
		if !ok {
			return nil, errors.Errorf("unknown collation %s", mysqlTableSchema.Collation)
		}
		mysqlTableSchema.DefaultCharset = collationCharset
	}

	charsetMatches := false
	collationMatches := false

	if mysqlTableSchema.DefaultCharset == existingTableCharset {
		charsetMatches = true
	} else if mysqlTableSchema.DefaultCharset == "" && existingTableCharset == databaseCharset {
		charsetMatches = true
	}

	if mysqlTableSchema.Collation == existingTableCollation {
		collationMatches = true
	}

	if charsetMatches && collationMatches {
		return []string{}, nil
	}

	if mysqlTableSchema.Collation == "" {
		return []string{
			fmt.Sprintf("alter table %s convert to character set %s", tableName, mysqlTableSchema.DefaultCharset),
		}, nil
	} else {
		return []string{
			fmt.Sprintf("alter table %s convert to character set %s collate %s", tableName, mysqlTableSchema.DefaultCharset, mysqlTableSchema.Collation),
		}, nil
	}
}

func buildColumnStatements(table *tableMetadata, tableName string, mysqlTableSchema *schemasv1alpha4.MysqlTableSchema) ([]string, error) {
	alterAndDropStatements := []string{}
	foundColumnNames := []string{}
	for _, col := range table.columns {
		dataType := col.dataType
		ignoreMaxLength := false
		if dataType == "text" || dataType == "tinytext" || dataType == "mediumtext" || dataType == "longtext" ||
			dataType == "blob" || dataType == "tinyblob" || dataType == "mediumblob" || dataType == "longblob" {

			ignoreMaxLength = true
		}

		if isParameterizedColumnType(dataType) {
			var err error
			dataType, err = maybeParseParameterizedColumnType(dataType)
			if err != nil {
				return nil, errors.Wrap(err, "failed to parse parameterized column type")
			}
		} else if col.maxLength.Valid && !ignoreMaxLength {
			dataType = fmt.Sprintf("%s (%d)", dataType, col.maxLength.Int64)
		}

		foundColumnNames = append(foundColumnNames, col.name)

		existingColumn := types.Column{
			Name:        col.name,
			DataType:    dataType,
			Constraints: &types.ColumnConstraints{},
			Attributes:  &types.ColumnAttributes{},
			Charset:     col.charset.String,
			Collation:   col.collation.String,
		}

		if col.nullable == "NO" {
			existingColumn.Constraints.NotNull = &trueValue
		} else {
			existingColumn.Constraints.NotNull = &falseValue
		}

		if strings.Contains(col.extra, "auto_increment") {
			existingColumn.Attributes.AutoIncrement = &trueValue
		} else {
			existingColumn.Attributes.AutoIncrement = &falseValue
		}

		existingColumn.Attributes.OnUpdate = onUpdateFromExtra(col.extra)

		if col.defaultValue.Valid {
			existingColumn.ColumnDefault = &col.defaultValue.String
		}

		columnStatement, err := AlterColumnStatements(tableName, mysqlTableSchema.PrimaryKey, mysqlTableSchema.Columns, &existingColumn, table.charset, table.collation)
		if err != nil {
			return nil, errors.Wrap(err, "failed to create alter column statement")
		}

		alterAndDropStatements = append(alterAndDropStatements, columnStatement...)
	}

	for _, desiredColumn := range mysqlTableSchema.Columns {
		isColumnPresent := false
		for _, foundColumn := range foundColumnNames {
			if foundColumn == desiredColumn.Name {
				isColumnPresent = true
			}
		}

		if !isColumnPresent {
			statement, err := InsertColumnStatement(tableName, desiredColumn)
			if err != nil {
				return nil, errors.Wrap(err, "failed to create insert column statement")
			}

			alterAndDropStatements = append(alterAndDropStatements, statement)
		}
	}

	return alterAndDropStatements, nil
}

func primaryKeyChanges(current *types.KeyConstraint, tableName string, schema *schemasv1alpha4.MysqlTableSchema) (drop, add []string) {
	var desired *types.KeyConstraint
	if len(schema.PrimaryKey) > 0 {
		desired = &types.KeyConstraint{IsPrimary: true, Columns: schema.PrimaryKey}
	}
	if desired.Equals(current) {
		return nil, nil
	}
	if current != nil {
		drop = append(drop, AlterRemoveConstrantStatement{TableName: tableName, Constraint: *current}.String())
	}
	if desired != nil {
		add = append(add, AlterAddConstrantStatement{TableName: tableName, Constraint: *desired}.String())
	}
	return drop, add
}

func buildForeignKeyStatements(currentForeignKeys []*types.ForeignKey, tableName string, mysqlTableSchema *schemasv1alpha4.MysqlTableSchema) []string {
	foreignKeyStatements := []string{}

	for _, foreignKey := range mysqlTableSchema.ForeignKeys {
		var statement string
		var matchedForeignKey *types.ForeignKey
		for _, currentForeignKey := range currentForeignKeys {
			if currentForeignKey.Equals(types.MysqlSchemaForeignKeyToForeignKey(foreignKey)) {
				goto Next
			}

			matchedForeignKey = currentForeignKey
		}

		// drop and readd?  is this always ok
		// TODO can we alter
		if matchedForeignKey != nil {
			statement = RemoveForeignKeyStatement(tableName, matchedForeignKey)
			foreignKeyStatements = append(foreignKeyStatements, statement)
		}

		statement = AddForeignKeyStatement(tableName, foreignKey)
		foreignKeyStatements = append(foreignKeyStatements, statement)

	Next:
	}

	for _, currentForeignKey := range currentForeignKeys {
		var statement string
		for _, foreignKey := range mysqlTableSchema.ForeignKeys {
			if currentForeignKey.Equals(types.MysqlSchemaForeignKeyToForeignKey(foreignKey)) {
				goto NextCurrentFK
			}
		}

		statement = RemoveForeignKeyStatement(tableName, currentForeignKey)
		foreignKeyStatements = append(foreignKeyStatements, statement)

	NextCurrentFK:
	}

	return foreignKeyStatements
}

func indexChanges(current []*types.Index, tableName string, schema *schemasv1alpha4.MysqlTableSchema) (drop, add []string) {
	byName := make(map[string]*types.Index, len(current))
	for _, index := range current {
		byName[index.Name] = index
	}
	for _, desired := range schema.Indexes {
		index := types.MysqlSchemaIndexToIndex(desired)
		if index.Name == "" {
			index.Name = types.GenerateMysqlIndexName(tableName, desired)
		}
		if existing := byName[index.Name]; existing != nil && existing.Equals(index) {
			delete(byName, index.Name)
			continue
		}
		add = append(add, AddIndexStatement(tableName, desired))
	}
	// Preserve the order returned by MySQL.
	for _, index := range current {
		if byName[index.Name] != nil {
			drop = append(drop, RemoveIndexStatement(tableName, index))
		}
	}
	return drop, add
}
