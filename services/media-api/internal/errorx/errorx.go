package errorx

import (
	"errors"

	"github.com/aittacms/apikit/apperror"
)

type CodeError = apperror.AppError

func NewCodeError(code, message string) error {
	return apperror.New(code, errors.New(message))
}
