// SPDX-License-Identifier: MIT
package dream

import "encoding/json"

// StructuredRequest is one narrow question whose answer must match Schema.
type StructuredRequest struct {
	System    string
	Prompt    string
	Schema    json.RawMessage
	MaxTokens int
}

// StructuredInvoker is implemented by backends that can constrain output to a
// JSON schema. Backends without it get the schema described in the prompt.
type StructuredInvoker interface {
	Invoker
	InvokeStructured(req StructuredRequest) (InvokeResult, error)
}

// invokeStructured asks inv one question, constrained when the backend can.
func invokeStructured(inv Invoker, req StructuredRequest) (InvokeResult, error) {
	if si, ok := inv.(StructuredInvoker); ok {
		return si.InvokeStructured(req)
	}
	return inv.Invoke(req.System+"\n\n"+req.Prompt+"\n\nAnswer with one JSON object matching this schema:\n"+string(req.Schema), "")
}
