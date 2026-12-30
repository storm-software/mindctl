package a2a

import "encoding/json"

// Error is a failure with its JSON-RPC code. Its message is sent to clients.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Is compares codes, so that an error with its own message still matches.
func (e *Error) Is(target error) bool {
	other, ok := target.(*Error)
	return ok && other.Code == e.Code
}

// With returns the same error with a message of its own.
func (e *Error) With(message string) *Error { return &Error{Code: e.Code, Message: message} }

var (
	ErrParse          = &Error{-32700, "Invalid JSON payload"}
	ErrInvalidRequest = &Error{-32600, "Request payload validation error"}
	ErrMethodNotFound = &Error{-32601, "Method not found"}
	ErrInvalidParams  = &Error{-32602, "Invalid parameters"}
	ErrInternal       = &Error{-32603, "Internal error"}

	ErrTaskNotFound                 = &Error{-32001, "Task not found"}
	ErrTaskNotCancelable            = &Error{-32002, "Task cannot be canceled"}
	ErrPushNotificationNotSupported = &Error{-32003, "Push notifications are not supported"}
	ErrUnsupportedOperation         = &Error{-32004, "This operation is not supported"}
	ErrContentTypeNotSupported      = &Error{-32005, "Incompatible content types"}
	ErrVersionNotSupported          = &Error{-32009, "Only A2A version " + Version + " is supported"}
)

// reasons name the errors of the protocol itself in their details.
var reasons = map[int]string{
	ErrTaskNotFound.Code:                 "TASK_NOT_FOUND",
	ErrTaskNotCancelable.Code:            "TASK_NOT_CANCELABLE",
	ErrPushNotificationNotSupported.Code: "PUSH_NOTIFICATION_NOT_SUPPORTED",
	ErrUnsupportedOperation.Code:         "UNSUPPORTED_OPERATION",
	ErrContentTypeNotSupported.Code:      "CONTENT_TYPE_NOT_SUPPORTED",
	ErrVersionNotSupported.Code:          "VERSION_NOT_SUPPORTED",
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) wire() *rpcError {
	wire := &rpcError{Code: e.Code, Message: e.Message}
	if reason := reasons[e.Code]; reason != "" {
		wire.Data, _ = json.Marshal([]map[string]string{{
			"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason, "domain": "a2a-protocol.org",
		}})
	}
	return wire
}
