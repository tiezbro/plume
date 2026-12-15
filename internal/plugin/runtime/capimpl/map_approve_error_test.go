// map_approve_error_test.go 验证审批卡超时包装的 context.DeadlineExceeded 映射为 CodeDeadlineExceeded 而非 CodeHandlerError。
package capimpl

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestMapApproveErrorPreservesDeadlineAndCancelCodes(t *testing.T) {
	timeoutErr := mapApproveError(context.Background(), fmt.Errorf("approval timed out: %w", context.DeadlineExceeded))
	var perr *pluginapi.Error
	if !errors.As(timeoutErr, &perr) || perr.Code != pluginapi.CodeDeadlineExceeded {
		t.Fatalf("wrapped DeadlineExceeded must map to CodeDeadlineExceeded, got %v", timeoutErr)
	}

	cancelErr := mapApproveError(context.Background(), fmt.Errorf("approval cancelled: %w", context.Canceled))
	if !errors.As(cancelErr, &perr) || perr.Code != pluginapi.CodeCancelled {
		t.Fatalf("wrapped Canceled must map to CodeCancelled, got %v", cancelErr)
	}

	otherErr := mapApproveError(context.Background(), errors.New("boom"))
	if !errors.As(otherErr, &perr) || perr.Code != pluginapi.CodeHandlerError {
		t.Fatalf("generic error should still map to CodeHandlerError, got %v", otherErr)
	}
}
