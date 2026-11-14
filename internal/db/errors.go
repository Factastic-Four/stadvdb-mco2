package db

import (
	"errors"

	"github.com/go-sql-driver/mysql"
)

const (
	mysqlLockWaitTimeout uint16 = 1205
	mysqlDeadlock        uint16 = 1213
)

var (
	ErrNotFound = errors.New("not found")
	ErrNodeDown = errors.New("node is down")
)

func hasMySQLCode(err error, code uint16) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == code
}

func IsDeadlock(err error) bool {
	return hasMySQLCode(err, mysqlDeadlock)
}

func IsLockWaitTimeout(err error) bool {
	return hasMySQLCode(err, mysqlLockWaitTimeout)
}

func IsConflict(err error) bool {
	return IsDeadlock(err) || IsLockWaitTimeout(err)
}
