package main

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed postgres.sql
var postgresSchema string

type repositoryDB struct {
	*sql.DB
	postgres bool
}

func (db *repositoryDB) bind(query string) string {
	if !db.postgres {
		return query
	}
	query = strings.ReplaceAll(query, "unixepoch()", "floor(extract(epoch from statement_timestamp()))::bigint")
	query = strings.ReplaceAll(query, "rowid", "sequence_id")
	var bound strings.Builder
	index := 0
	// The repository's fixed SQL statements use question marks only as parameters.
	for i, part := range strings.Split(query, "?") {
		if i > 0 {
			index++
			fmt.Fprintf(&bound, "$%d", index)
		}
		bound.WriteString(part)
	}
	return bound.String()
}

func (db *repositoryDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.DB.ExecContext(ctx, db.bind(query), args...)
}

func (db *repositoryDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.DB.QueryContext(ctx, db.bind(query), args...)
}

func (db *repositoryDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.DB.QueryRowContext(ctx, db.bind(query), args...)
}

func openPostgresRepositoryJobs(ctx context.Context, dsn string) (*repositoryJobs, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(8)
	migrate := func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(1705595001)"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, postgresSchema); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize PostgreSQL schema: %w", err)
	}
	return &repositoryJobs{db: &repositoryDB{DB: db, postgres: true}, github: githubArchiveClient()}, nil
}
