package cop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/dgageot/rubocop-go/cop"
)

func TestFuncReportsAtTheEndWhatFinallyReturns(t *testing.T) {
	t.Parallel()
	late := []cop.Offense{{Message: "late"}}
	var c cop.Finisher = cop.New(cop.Meta{Name: "Test/Late"}, nil, cop.WithFinally(func() []cop.Offense { return late }))

	assert.Equal(t, late, c.Finish())
}

func TestFuncReportsNothingAtTheEndWithoutFinally(t *testing.T) {
	t.Parallel()

	assert.Empty(t, cop.New(cop.Meta{Name: "Test/Silent"}, nil).Finish())
}
