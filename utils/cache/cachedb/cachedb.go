package cachedb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const driverName = "sqlite3"

const (
	sqlCreateTable = `CREATE TABLE IF NOT EXISTS '%s' (key STRING PRIMARY KEY, value STRING, ttl DATETIME KEY);`
	sqlRead        = `SELECT value FROM '%s' WHERE key == ? AND ttl > unixepoch();`
	sqlWrite       = `INSERT OR REPLACE INTO '%s' (key, value, ttl) VALUES (?, ?, ?);`
)

var (
	Enabled atomic.Bool
	path    string = os.TempDir() + "/murex-temp-cache.db" // allows tests to run without contaminating regular cachedb
)

func dbConnect() *sql.DB {
	db, err := sql.Open(driverName, fmt.Sprintf("file:%s?cache=shared", path))
	if err != nil {
		dbFailed("opening cache database", err)
		return nil
	}

	db.SetMaxOpenConns(1)

	Enabled.Store(true)
	return db
}

func CreateTable(namespace string) {
	db := dbConnect()
	if db == nil {
		return
	}
	defer db.Close()

	if !Enabled.Load() {
		return
	}

	_, err := db.Exec(fmt.Sprintf(sqlCreateTable, namespace))
	if err != nil {
		dbFailed("creating table "+namespace, err)
	}
}

func dbFailed(message string, err error) {
	log.Printf("[warn] cache: %s: %v", message, err)
	Enabled.Store(false)
}

func Read(namespace string, key string, ptr any) bool {
	db := dbConnect()
	if db == nil {
		return false
	}
	defer db.Close()
	if ptr == nil {
		return false
	}

	rows, err := db.Query(fmt.Sprintf(sqlRead, namespace), key)
	if err != nil {
		dbFailed("querying cache in "+namespace, err)
		return false
	}
	defer rows.Close()

	ok := rows.Next()
	if !ok {
		if err := rows.Err(); err != nil {
			dbFailed("reading cache in "+namespace, err)
			return false
		}
		return false
	}

	var s string
	err = rows.Scan(&s)
	if err != nil {
		dbFailed("reading cache in "+namespace, err)
		return false
	}

	if err = rows.Close(); err != nil {
		dbFailed("closing cache post read in "+namespace, err)
		return false
	}

	if len(s) == 0 { // nothing returned
		return false
	}

	if err := json.Unmarshal([]byte(s), ptr); err != nil {
		dbFailed(fmt.Sprintf("unmarshalling cache in %s: %T", namespace, ptr), err)
		return false
	}

	return true
}

func Write(namespace string, key string, value any, ttl time.Time) {
	db := dbConnect()
	if db == nil {
		return
	}
	defer db.Close()

	if value == nil {
		return
	}

	b, err := json.Marshal(value)
	if err != nil {
		dbFailed(fmt.Sprintf("marshalling cache in %s: %T", namespace, value), err)
		return
	}

	_, err = db.Exec(fmt.Sprintf(sqlWrite, namespace), key, string(b), ttl.Unix())
	if err != nil {
		dbFailed("writing to cache in "+namespace, err)
		return
	}
}

func SetPath(newPath string) {
	path = newPath
}

func GetPath() string {
	return path
}
