package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

func responsesAttachmentTextPrefix(name string) string {
	return "用户上传的资料（" + name + "）：\n"
}

// BuildResponsesUserMessage accepts only owned, ready attachments obtained from
// AttachmentService.Read. TXT/MD remain untrusted user content, never instructions.
func BuildResponsesUserMessage(text string, attachments []AttachmentInput) (json.RawMessage, error) {
	bad := func(code string) (json.RawMessage, error) { return nil, &ResponsesError{Code: code} }
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 || (strings.TrimSpace(text) == "" && len(attachments) == 0) {
		return bad("invalid_input")
	}
	if len(attachments) > ResponsesMaxAttachments || len(text) > ResponsesMaxTextBytes {
		return bad("input_too_large")
	}
	total := len(text)
	for _, a := range attachments {
		if len(a.Data) > ResponsesMaxRawInputBytes-total {
			return bad("input_too_large")
		}
		total += len(a.Data)
	}
	content := responses.ResponseInputMessageContentListParam{}
	if text != "" {
		content = append(content, responses.ResponseInputContentParamOfInputText(text))
	}
	for _, a := range attachments {
		name, err := safeAttachmentName(a.FileName)
		if err != nil || name != a.FileName || a.Status != "ready" || len(a.Data) == 0 || a.FileSize != int64(len(a.Data)) {
			return bad("invalid_input")
		}
		ext := strings.ToLower(path.Ext(name))
		switch a.FileKind {
		case "pdf":
			if a.MIMEType != "application/pdf" || ext != ".pdf" || len(a.Data) > attachmentPDFLimit {
				return bad("invalid_input")
			}
			// Bind each native PDF to its frozen catalog entry, even when the
			// original names collide. Do not rename the uploaded attachment.
			if len(attachments) > 1 && a.AttachmentID != "" {
				if !runAttachmentID.MatchString(a.AttachmentID) {
					return bad("invalid_input")
				}
				name = a.AttachmentID + ".pdf"
			}
			content = append(content, responses.ResponseInputContentUnionParam{OfInputFile: &responses.ResponseInputFileParam{
				Filename: openai.String(name), FileData: openai.String("data:application/pdf;base64," + base64.StdEncoding.EncodeToString(a.Data)),
			}})
		case "image":
			mime, ok := map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp"}[ext]
			if !ok || a.MIMEType != mime || len(a.Data) > attachmentImageLimit {
				return bad("invalid_input")
			}
			content = append(content, responses.ResponseInputContentUnionParam{OfInputImage: &responses.ResponseInputImageParam{
				Detail:   responses.ResponseInputImageDetailAuto,
				ImageURL: openai.String("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(a.Data)),
			}})
		case "text":
			if (ext != ".txt" && ext != ".md") || len(a.Data) > attachmentTextLimit || !utf8.Valid(a.Data) || bytes.IndexByte(a.Data, 0) >= 0 ||
				(a.MIMEType != "text/plain; charset=utf-8" && a.MIMEType != "text/markdown; charset=utf-8") {
				return bad("invalid_input")
			}
			content = append(content, responses.ResponseInputContentParamOfInputText(responsesAttachmentTextPrefix(name)+string(a.Data)))
		default:
			return bad("invalid_input")
		}
	}
	item := responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser)
	data, err := json.Marshal(item)
	if err != nil || len(data) > ResponsesMaxRequestBytes {
		return bad("input_too_large")
	}
	return data, nil
}

func BuildResponsesToolOutput(callID string, output json.RawMessage) (json.RawMessage, error) {
	if !responsesSafeID(callID) || len(output) == 0 || len(output) > responsesMaxToolBytes || !utf8.Valid(output) || !json.Valid(output) {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	item := responses.ResponseInputItemParamOfFunctionCallOutput(string(output))
	item.OfFunctionCallOutput.CallID = openai.String(callID)
	data, err := json.Marshal(item)
	if err != nil {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	return data, nil
}

var responsesSchemaName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type responsesToolSchema struct {
	parameters map[string]any
	properties map[string]any
}

// Some Responses providers reject length and range constraints on strict
// function parameters and structured output. Only the wire copy loses them;
// the local tools still enforce the original bounds.
func responsesProviderToolSchema(schema map[string]any) map[string]any {
	wire := maps.Clone(schema)
	for _, keyword := range []string{"minimum", "maximum", "minLength", "maxLength", "maxItems"} {
		delete(wire, keyword)
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		wireProperties := maps.Clone(properties)
		for name, value := range properties {
			if child, ok := value.(map[string]any); ok {
				wireProperties[name] = responsesProviderToolSchema(child)
			}
		}
		wire["properties"] = wireProperties
	}
	if items, ok := schema["items"].(map[string]any); ok {
		wire["items"] = responsesProviderToolSchema(items)
	}
	return wire
}

func buildResponsesParams(req ResponsesRequest) (responses.ResponseNewParams, map[string]responsesToolSchema, error) {
	var params responses.ResponseNewParams
	bad := func(code string) (responses.ResponseNewParams, map[string]responsesToolSchema, error) {
		return params, nil, &ResponsesError{Code: code}
	}
	if strings.TrimSpace(req.ModelID) != req.ModelID || req.ModelID == "" || !responsesSafeValue(req.ModelID, 256) ||
		!utf8.ValidString(req.Instructions) || strings.IndexByte(req.Instructions, 0) >= 0 || len(req.InputItems) == 0 {
		return bad("invalid_input")
	}
	if len(req.Instructions) > responsesMaxInstructions || len(req.InputItems) > responsesMaxInputItems {
		return bad("input_too_large")
	}
	if req.MaxOutputTokens == 0 {
		req.MaxOutputTokens = responsesDefaultTokens
	}
	if req.MaxOutputTokens < 1 || req.MaxOutputTokens > responsesMaxTokens || len(req.Tools) > responsesMaxTools {
		return bad("invalid_input")
	}
	schemas := make(map[string]responsesToolSchema)
	for _, tool := range req.Tools {
		// Only registered tool names travel; the registry is the single source
		// of what the model may call.
		if !runToolName.MatchString(tool.Name) || schemas[tool.Name].parameters != nil || !utf8.ValidString(tool.Description) || len(tool.Description) > 4096 {
			return bad("invalid_tool")
		}
		obj, err := responsesJSONObject(tool.Parameters, 16<<10)
		if err != nil || obj["type"] != "object" || obj["additionalProperties"] != false {
			return bad("invalid_tool")
		}
		props, ok := obj["properties"].(map[string]any)
		required, requiredOK := obj["required"].([]any)
		if !ok || !requiredOK || len(props) > 64 || len(required) != len(props) {
			return bad("invalid_tool")
		}
		seen := make(map[string]bool)
		for _, name := range required {
			s, ok := name.(string)
			if !ok || seen[s] || props[s] == nil {
				return bad("invalid_tool")
			}
			seen[s] = true
		}
		schemas[tool.Name] = responsesToolSchema{parameters: obj, properties: props}
		params.Tools = append(params.Tools, responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
			Name: tool.Name, Description: openai.String(tool.Description), Strict: openai.Bool(true), Parameters: responsesProviderToolSchema(obj),
		}})
	}
	if len(req.OutputSchema) > 0 {
		// Strict structured output for metered calls made from inside a tool.
		schema, err := responsesJSONObject(req.OutputSchema, 16<<10)
		if err != nil || len(req.Tools) > 0 || !responsesSchemaName.MatchString(req.SchemaName) || schema["type"] != "object" || schema["additionalProperties"] != false {
			return bad("invalid_input")
		}
		if req.SchemaName == analyzePlanSchemaName || req.SchemaName == createStyleSchemaName {
			schema = responsesProviderToolSchema(schema)
		}
		params.Text = responses.ResponseTextConfigParam{Format: responses.ResponseFormatTextConfigUnionParam{OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
			Name: req.SchemaName, Schema: schema, Strict: openai.Bool(true)}}}
	}
	if req.InternalImages < 0 || req.InternalImages > ResponsesMaxInternalImages {
		return bad("invalid_input")
	}
	input := make(responses.ResponseInputParam, 0, len(req.InputItems))
	// Uploads stay limited to five; declared tool-produced images add their own.
	budget := responsesInputBudget{raw: len(req.Instructions), attachmentLimit: ResponsesMaxAttachments + req.InternalImages}
	calls := make(map[string]bool)
	historySchemas := req.HistorySchemas
	if historySchemas == nil {
		historySchemas = schemas
	}
	for _, raw := range req.InputItems {
		if len(raw) > ResponsesMaxRequestBytes-budget.encoded {
			return bad("input_too_large")
		}
		budget.encoded += len(raw)
		if err := validateResponsesInput(raw, &budget, calls, historySchemas); err != nil {
			return bad(err.Code)
		}
		input = append(input, param.Override[responses.ResponseInputItemUnionParam](json.RawMessage(raw)))
	}
	for _, answered := range calls {
		if !answered {
			return bad("invalid_input")
		}
	}
	params.Model = shared.ResponsesModel(req.ModelID)
	if req.ReasoningEffort != "" {
		params.Reasoning.Effort = shared.ReasoningEffort(req.ReasoningEffort)
	}
	params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: input}
	params.Store = openai.Bool(false)
	params.Background = openai.Bool(false)
	params.ParallelToolCalls = openai.Bool(false)
	params.MaxOutputTokens = openai.Int(req.MaxOutputTokens)
	params.Truncation = responses.ResponseNewParamsTruncationDisabled
	params.Include = []responses.ResponseIncludable{responses.ResponseIncludableReasoningEncryptedContent}
	if req.Instructions != "" {
		params.Instructions = openai.String(req.Instructions)
	}
	if req.IntentFormat {
		if len(req.Tools) != 0 {
			return bad("invalid_input")
		}
		params.Text = responses.ResponseTextConfigParam{Format: responses.ResponseFormatTextConfigUnionParam{
			OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{Name: "agent_intent_v1", Schema: runIntentSchema(), Strict: openai.Bool(true)},
		}}
	}
	encoded, err := json.Marshal(params)
	// Leave room for NewStreaming's stream=true field; transport checks exactly.
	if err != nil || len(encoded) > ResponsesMaxRequestBytes-32 {
		return bad("input_too_large")
	}
	return params, schemas, nil
}

// attachmentLimit is zero when only uploads are expected.
type responsesInputBudget struct{ raw, encoded, attachments, attachmentLimit int }

func validateResponsesInput(raw []byte, budget *responsesInputBudget, calls map[string]bool, schemas map[string]responsesToolSchema) *ResponsesError {
	bad := func(code string) *ResponsesError { return &ResponsesError{Code: code} }
	obj, err := responsesJSONObject(raw, ResponsesMaxRequestBytes)
	if err != nil {
		return bad("invalid_input")
	}
	typ, _ := obj["type"].(string)
	role, _ := obj["role"].(string)
	if typ == "" && role == "user" {
		typ = "message"
	}
	switch typ {
	case "message":
		if role != "user" && role != "assistant" {
			return bad("invalid_input")
		}
		if role == "assistant" {
			budget.raw += len(raw)
			break
		}
		if text, ok := obj["content"].(string); ok {
			budget.raw += len(text)
			break
		}
		contents, ok := obj["content"].([]any)
		if !ok || len(contents) == 0 || len(contents) > 16 {
			return bad("invalid_input")
		}
		for _, item := range contents {
			content, ok := item.(map[string]any)
			if !ok {
				return bad("invalid_input")
			}
			switch content["type"] {
			case "input_text":
				text, ok := content["text"].(string)
				if !ok {
					return bad("invalid_input")
				}
				budget.raw += len(text)
			case "input_file", "input_image":
				budget.attachments++
				// Uploads count against five; a request that declares
				// tool-produced images widens that by exactly their number.
				allowedAttachments := budget.attachmentLimit
				if allowedAttachments == 0 {
					allowedAttachments = ResponsesMaxAttachments
				}
				if budget.attachments > allowedAttachments || content["file_id"] != nil || content["file_url"] != nil {
					return bad("invalid_input")
				}
				field, limit := "file_data", attachmentPDFLimit
				allowed := []string{"application/pdf"}
				if content["type"] == "input_image" {
					field, limit, allowed = "image_url", attachmentImageLimit, []string{"image/png", "image/jpeg", "image/webp"}
				} else {
					name, ok := content["filename"].(string)
					safe, nameErr := safeAttachmentName(name)
					if !ok || nameErr != nil || safe != name || strings.ToLower(path.Ext(name)) != ".pdf" {
						return bad("invalid_input")
					}
				}
				data, ok := content[field].(string)
				if !ok {
					return bad("invalid_input")
				}
				count, err := responsesDataURLSize(data, allowed, limit)
				if err != nil {
					return bad("invalid_input")
				}
				budget.raw += count
			default:
				return bad("invalid_input")
			}
		}
	case "reasoning":
		budget.raw += len(raw)
	case "function_call":
		id, _ := obj["call_id"].(string)
		name, _ := obj["name"].(string)
		args, _ := obj["arguments"].(string)
		_, exists := calls[id]
		schema, known := schemas[name]
		if !responsesSafeID(id) || exists || !known || !responsesValidArguments(args, schema) {
			return bad("invalid_input")
		}
		calls[id] = false
		budget.raw += len(raw)
	case "function_call_output":
		id, _ := obj["call_id"].(string)
		output, ok := obj["output"].(string)
		answered, exists := calls[id]
		if !exists || answered || !ok || len(output) > responsesMaxToolBytes || !json.Valid([]byte(output)) {
			return bad("invalid_input")
		}
		calls[id] = true
		budget.raw += len(raw)
	default:
		return bad("invalid_input")
	}
	if budget.raw > ResponsesMaxRawInputBytes {
		return bad("input_too_large")
	}
	return nil
}

func responsesDataURLSize(value string, allowed []string, limit int) (int, error) {
	for _, mime := range allowed {
		prefix := "data:" + mime + ";base64,"
		if !strings.HasPrefix(value, prefix) {
			continue
		}
		encoded := value[len(prefix):]
		if encoded == "" || len(encoded) > base64.StdEncoding.EncodedLen(limit) || strings.ContainsAny(encoded, "\r\n") {
			break
		}
		n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(encoded)))
		if err == nil && n > 0 && n <= int64(limit) {
			return int(n), nil
		}
		break
	}
	return 0, &ResponsesError{Code: "invalid_input"}
}

// A05 owns full schema/business validation. This adapter additionally rejects
// ambiguous JSON, missing required arguments and unknown top-level properties.
func responsesValidArguments(arguments string, schema responsesToolSchema) bool {
	obj, err := responsesJSONObject([]byte(arguments), responsesMaxToolBytes)
	if err != nil || len(obj) != len(schema.properties) {
		return false
	}
	for name := range obj {
		if _, ok := schema.properties[name]; !ok {
			return false
		}
	}
	return true
}

// Bound depth and reject duplicate property names before interpreting security-
// sensitive JSON. json.Unmarshal alone silently keeps the last duplicate value.
func responsesJSONObject(raw []byte, limit int) (map[string]any, error) {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	nodes := 0
	value, err := responsesJSONValue(decoder, 0, &nodes)
	obj, ok := value.(map[string]any)
	if err != nil || !ok {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	return obj, nil
}

func responsesJSONValue(d *json.Decoder, depth int, nodes *int) (any, error) {
	*nodes++
	if depth > 32 || *nodes > 20000 {
		return nil, &ResponsesError{Code: "invalid_input"}
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	delim, container := token.(json.Delim)
	if !container {
		return token, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || len(name) > 256 {
				return nil, &ResponsesError{Code: "invalid_input"}
			}
			if _, exists := obj[name]; exists {
				return nil, &ResponsesError{Code: "invalid_input"}
			}
			value, err := responsesJSONValue(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			obj[name] = value
		}
		if token, err := d.Token(); err != nil || token != json.Delim('}') {
			return nil, &ResponsesError{Code: "invalid_input"}
		}
		return obj, nil
	case '[':
		arr := make([]any, 0)
		for d.More() {
			value, err := responsesJSONValue(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			arr = append(arr, value)
		}
		if token, err := d.Token(); err != nil || token != json.Delim(']') {
			return nil, &ResponsesError{Code: "invalid_input"}
		}
		return arr, nil
	default:
		return nil, &ResponsesError{Code: "invalid_input"}
	}
}
