package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// PrivateTexts is everything in a job database that says who archives what, and that a
// bundle for developers must not hold.
type PrivateTexts struct {
	// Texts are links, items, titles, collections and names.
	Texts []string
	// Numbers are the IDs of users and chats.
	Numbers []int64
	// Sealed are the encrypted logins.
	Sealed []string
	// Problems are the messages of jobs that did not end well, with how often each
	// one is there. They hold private texts, too.
	Problems []ProblemText
}

// ProblemText is the message of jobs in the same trouble.
type ProblemText struct {
	Kind, State, Message string
	Count                int64
}

// privateColumns lists the queries for each kind of text, with the format that brought
// the table.
var privateColumns = []struct {
	since int
	query string
}{
	{1, `SELECT url FROM jobs UNION SELECT identifier FROM jobs UNION SELECT item_url FROM jobs`},
	{1, `SELECT DISTINCT atom FROM jobs, json_tree(CASE WHEN json_valid(options) THEN options ELSE '{}' END)
		WHERE type = 'text' AND (path LIKE '$.meta%' OR path = '$.upload.names' OR fullkey IN ('$.collection', '$.upload.identifier', '$.own_item', '$.session'))`},
	{3, `SELECT id FROM channels UNION SELECT url FROM channels UNION SELECT collection FROM channels
		UNION SELECT video_id FROM channel_observations UNION SELECT url FROM channel_observations
		UNION SELECT title FROM channel_observations`},
	{4, `SELECT name FROM live_segments UNION SELECT path FROM live_segments`},
	{5, `SELECT label FROM proxies UNION SELECT name FROM cookie_sessions`},
	{13, `SELECT target FROM publish_confirmations UNION SELECT user_name FROM publish_confirmations`},
	{14, `SELECT identifier FROM refused_uploads`},
	{15, `SELECT identifier FROM sent_uploads`},
}

var privateNumbers = []struct {
	since int
	query string
}{
	{1, `SELECT user_id FROM jobs UNION SELECT chat_id FROM jobs`},
	{3, `SELECT user_id FROM channels UNION SELECT chat_id FROM channels`},
	{5, `SELECT user_id FROM cookie_sessions UNION SELECT user_id FROM proxies`},
	{13, `SELECT user_id FROM publish_confirmations`},
}

// maxProblems limits how many different messages are read.
const maxProblems = 60

// ReadPrivateTexts reads the database at path without changing it.
func ReadPrivateTexts(ctx context.Context, path string) (texts PrivateTexts, err error) {
	db, err := openReading(path)
	if err != nil {
		return texts, fmt.Errorf("read the private texts of the queue: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var format int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&format); err != nil {
		return texts, fmt.Errorf("read the private texts of the queue: %w", err)
	}
	read := func(since int, query string, into *[]string) {
		if err == nil && format >= since {
			err = eachText(ctx, db, query, func(text string) { *into = append(*into, text) })
		}
	}
	for _, column := range privateColumns {
		read(column.since, column.query, &texts.Texts)
	}
	read(5, `SELECT secret FROM cookie_sessions UNION SELECT secret FROM proxies`, &texts.Sealed)
	var numbers []string
	for _, column := range privateNumbers {
		read(column.since, column.query, &numbers)
	}
	if err != nil {
		return texts, fmt.Errorf("read the private texts of the queue: %w", err)
	}
	for _, number := range numbers {
		if id, err := strconv.ParseInt(number, 10, 64); err == nil {
			texts.Numbers = append(texts.Numbers, id)
		}
	}
	if format >= 1 {
		if texts.Problems, err = problemTexts(ctx, db); err != nil {
			return texts, fmt.Errorf("read the problems of the jobs: %w", err)
		}
	}
	return texts, nil
}

func problemTexts(ctx context.Context, db *sql.DB) (problems []ProblemText, err error) {
	rows, err := db.QueryContext(ctx, `SELECT error_kind, state, error_message, COUNT(*) FROM jobs
		WHERE error_message <> '' GROUP BY 1, 2, 3 ORDER BY MAX(updated_at) DESC LIMIT ?`, maxProblems)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var one ProblemText
		if err := rows.Scan(&one.Kind, &one.State, &one.Message, &one.Count); err != nil {
			return nil, err
		}
		problems = append(problems, one)
	}
	return problems, rows.Err()
}

func eachText(ctx context.Context, db *sql.DB, query string, use func(string)) (err error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var text sql.NullString
		if err := rows.Scan(&text); err != nil {
			return err
		}
		if text.String != "" {
			use(text.String)
		}
	}
	return rows.Err()
}
