package daemon

import (
	"reflect"
	"testing"
)

func TestNativeToolDetails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   result
		output any
		want   result
	}{
		{"Bash", result{"command": "echo hello", "workdir": "test"}, result{"exitCode": float64(0), "stdout": "hello"}, result{"type": "shell", "command": "echo hello", "cwd": "test", "exitCode": float64(0), "output": "hello"}},
		{"read", result{"filePath": "x", "offset": float64(1)}, []any{result{"type": "text", "text": "body"}}, result{"type": "read", "filePath": "x", "offset": float64(1), "content": "body"}},
		{"edit", result{"path": "a", "edits": []any{result{"oldText": "old", "newText": ""}}}, result{"details": result{"diff": "delta"}}, result{"type": "edit", "filePath": "a", "oldString": "old", "newString": "", "unifiedDiff": "delta"}},
		{"Edit", result{"file_path": "a", "old_string": "old", "new_string": "new"}, nil, result{"type": "edit", "filePath": "a", "oldString": "old", "newString": "new"}},
		{"Write", result{"file_path": "b", "content": "hello"}, nil, result{"type": "write", "filePath": "b", "content": "hello"}},
		{"find", result{"pattern": "*.go"}, "test.go", result{"type": "search", "toolName": "search", "query": "*.go", "content": "test.go"}},
		{"read", result{"other": "x"}, nil, result{"type": "unknown", "input": result{"other": "x"}, "output": nil}},
	} {
		if d := nativeToolDetail(tc.name, tc.args, tc.output); !reflect.DeepEqual(d, tc.want) {
			t.Errorf("%s: got %v want %v", tc.name, d, tc.want)
		}
	}
}
