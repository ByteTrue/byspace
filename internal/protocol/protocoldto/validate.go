package protocoldto

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
)

// This file is the Go half of the generated structural contract evaluator. It carries no
// protocol field policy of its own: protocolContractJSON is generated from the same canonical
// Zod declarations as the TypeScript validators and the Go DTOs.

type protocolMessageRef struct {
	Ref  string `json:"$ref"`
	Name string `json:"name"`
}

type protocolContract struct {
	Types    map[string]protocolNamedType  `json:"types"`
	Messages map[string]protocolMessageRef `json:"messages"`
}

type protocolField struct {
	Name     string          `json:"name"`
	Type     protocolSchema  `json:"type"`
	Optional bool            `json:"optional"`
	Nullable bool            `json:"nullable"`
	Default  json.RawMessage `json:"default"`
}

type protocolNamedType struct {
	Kind          string            `json:"kind"`
	UnknownKeys   string            `json:"unknownKeys"`
	Catchall      *protocolSchema   `json:"catchall"`
	Fields        []protocolField   `json:"fields"`
	Discriminator string            `json:"discriminator"`
	Variants      []json.RawMessage `json:"variants"`
	ExtraFields   []protocolField   `json:"extraFields"`
	Values        []string          `json:"values"`
	Value         any               `json:"value"`
}

type protocolSchema struct {
	Kind             string            `json:"kind"`
	Trimmed          bool              `json:"trimmed"`
	MinLength        *int              `json:"minLength"`
	MaxLength        *int              `json:"maxLength"`
	Pattern          string            `json:"pattern"`
	PatternFlags     string            `json:"patternFlags"`
	Format           string            `json:"format"`
	Integer          bool              `json:"integer"`
	Minimum          *float64          `json:"minimum"`
	Maximum          *float64          `json:"maximum"`
	ExclusiveMinimum *float64          `json:"exclusiveMinimum"`
	ExclusiveMaximum *float64          `json:"exclusiveMaximum"`
	MinItems         *int              `json:"minItems"`
	MaxItems         *int              `json:"maxItems"`
	Items            *protocolSchema   `json:"items"`
	Keys             *protocolSchema   `json:"keys"`
	Values           json.RawMessage   `json:"values"`
	Name             string            `json:"name"`
	Value            any               `json:"value"`
	Variants         []json.RawMessage `json:"variants"`
	ExtraFields      []protocolField   `json:"extraFields"`
}

// ProtocolIssue identifies one structural validation failure.
type ProtocolIssue struct {
	Path    []any
	Code    string
	Message string
}

type ProtocolValidationError struct {
	Issues []ProtocolIssue
}

func (e *ProtocolValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		pathParts := make([]string, 0, len(issue.Path))
		for _, part := range issue.Path {
			pathParts = append(pathParts, fmt.Sprint(part))
		}
		parts = append(parts, strings.Join(pathParts, ".")+": "+issue.Message)
	}
	return strings.Join(parts, "; ")
}

func validationIssue(path []any, code, message string) error {
	return &ProtocolValidationError{
		Issues: []ProtocolIssue{{
			Path:    append([]any(nil), path...),
			Code:    code,
			Message: message,
		}},
	}
}

var (
	contractOnce sync.Once
	contractData *protocolContract
	contractErr  error
	guidPattern  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

func loadProtocolContract() (*protocolContract, error) {
	contractOnce.Do(func() {
		var contract protocolContract
		if err := json.Unmarshal([]byte(protocolContractJSON), &contract); err != nil {
			contractErr = err
			return
		}
		contractData = &contract
	})
	if contractErr != nil {
		return nil, contractErr
	}
	return contractData, nil
}

// ValidateProtocolMessage validates raw against the generated contract for message and returns
// the normalized JSON value (defaults applied, unknown keys stripped under the schema policy).
func ValidateProtocolMessage(message string, raw json.RawMessage) (json.RawMessage, error) {
	contract, err := loadProtocolContract()
	if err != nil {
		return nil, err
	}
	ref, ok := contract.Messages[message]
	if !ok {
		return nil, fmt.Errorf("unknown generated protocol message: %s", message)
	}
	typeName := ref.Ref
	if typeName == "" {
		typeName = ref.Name
	}
	return validateProtocolNamedJSON(contract, typeName, raw)
}

// ValidateProtocolType validates a named contract type directly, for nested payloads such as
// FirstAgentContext that are shared by multiple request messages.
func ValidateProtocolType(typeName string, raw json.RawMessage) (json.RawMessage, error) {
	contract, err := loadProtocolContract()
	if err != nil {
		return nil, err
	}
	return validateProtocolNamedJSON(contract, typeName, raw)
}

// DecodeProtocolMessage validates raw against the generated contract and decodes the normalized
// value into the generated DTO type T.
func DecodeProtocolMessage[T any](message string, raw json.RawMessage) (T, error) {
	var decoded T
	normalized, err := ValidateProtocolMessage(message, raw)
	if err != nil {
		return decoded, err
	}
	if err := json.Unmarshal(normalized, &decoded); err != nil {
		return decoded, err
	}
	return decoded, nil
}

// DecodeProtocolRequest is the handler-boundary variant of DecodeProtocolMessage. Dispatch has
// already established the message key from the envelope, so a direct handler caller that omits
// the top-level type tag is decoded against that established message; a present wrong tag still
// fails generated validation.
func DecodeProtocolRequest[T any](message string, raw json.RawMessage) (T, error) {
	var decoded T
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err == nil && fields != nil {
		if _, present := fields["type"]; !present {
			fields["type"] = json.RawMessage(strconv.Quote(message))
			encoded, err := json.Marshal(fields)
			if err != nil {
				return decoded, err
			}
			raw = encoded
		}
	}
	normalized, err := ValidateProtocolMessage(message, raw)
	if err != nil {
		return decoded, err
	}
	if err := json.Unmarshal(normalized, &decoded); err != nil {
		return decoded, err
	}
	return decoded, nil
}

func validateProtocolNamedJSON(contract *protocolContract, typeName string, raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodeProtocolJSON(raw)
	if err != nil {
		return nil, validationIssue(nil, "invalid_json", err.Error())
	}
	validator := &protocolValidator{contract: contract}
	normalized, err := validator.validateNamed(typeName, value, nil)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, validationIssue(nil, "invalid_json", err.Error())
	}
	return encoded, nil
}

func decodeProtocolJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected trailing JSON value")
		}
		return nil, err
	}
	return value, nil
}

type protocolValidator struct {
	contract *protocolContract
}

func appendPath(path []any, segment any) []any {
	next := make([]any, 0, len(path)+1)
	next = append(next, path...)
	return append(next, segment)
}

func (v *protocolValidator) validateNamed(name string, value any, path []any) (any, error) {
	target, ok := v.contract.Types[name]
	if !ok {
		return nil, validationIssue(path, "unknown_type", "Unknown generated protocol type: "+name)
	}
	switch target.Kind {
	case "object":
		return v.validateObject(target, value, path)
	case "discriminatedUnion":
		return v.validateDiscriminatedUnion(target, value, path)
	case "union":
		return v.validatePlainUnion(decodeVariants(target.Variants), target.ExtraFields, value, path)
	case "enum":
		return validateEnumValue(target.Values, value, path)
	case "literal":
		return validateLiteralValue(target.Value, value, path)
	default:
		return nil, validationIssue(path, "unknown_type", "Unknown generated named schema kind: "+target.Kind)
	}
}

func decodeVariants(raw []json.RawMessage) []protocolSchema {
	out := make([]protocolSchema, 0, len(raw))
	for _, item := range raw {
		var schema protocolSchema
		if json.Unmarshal(item, &schema) == nil {
			out = append(out, schema)
		}
	}
	return out
}

func (v *protocolValidator) validateSchema(schema *protocolSchema, value any, path []any) (any, error) {
	switch schema.Kind {
	case "string":
		return validateStringValue(schema, value, path)
	case "number":
		return validateNumberValue(schema, value, path)
	case "boolean":
		if _, ok := value.(bool); !ok {
			return nil, validationIssue(path, "invalid_type", "Expected boolean")
		}
		return value, nil
	case "literal":
		return validateLiteralValue(schema.Value, value, path)
	case "enum":
		var values []string
		if len(schema.Values) > 0 {
			if err := json.Unmarshal(schema.Values, &values); err != nil {
				return nil, validationIssue(path, "invalid_schema", err.Error())
			}
		}
		return validateEnumValue(values, value, path)
	case "unknown":
		return value, nil
	case "json":
		if !isJSONValue(value) {
			return nil, validationIssue(path, "invalid_type", "Expected JSON value")
		}
		return value, nil
	case "array":
		return v.validateArray(schema, value, path)
	case "record":
		return v.validateRecord(schema, value, path)
	case "ref":
		return v.validateNamed(schema.Name, value, path)
	case "union":
		return v.validatePlainUnion(decodeVariants(schema.Variants), schema.ExtraFields, value, path)
	default:
		return nil, validationIssue(path, "unknown_type", "Unknown generated schema kind: "+schema.Kind)
	}
}

func validateStringValue(schema *protocolSchema, value any, path []any) (any, error) {
	text, ok := value.(string)
	if !ok {
		return nil, validationIssue(path, "invalid_type", "Expected string")
	}
	if schema.Trimmed {
		text = strings.TrimFunc(text, func(r rune) bool {
			return r == '\ufeff' || strings.ContainsRune("\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000", r)
		})
	}
	length := len(utf16.Encode([]rune(text)))
	if schema.MinLength != nil && length < *schema.MinLength {
		return nil, validationIssue(path, "too_small", fmt.Sprintf("Expected at least %d character(s)", *schema.MinLength))
	}
	if schema.MaxLength != nil && length > *schema.MaxLength {
		return nil, validationIssue(path, "too_big", fmt.Sprintf("Expected at most %d character(s)", *schema.MaxLength))
	}
	if schema.Format == "guid" && !guidPattern.MatchString(text) {
		return nil, validationIssue(path, "invalid_format", "Invalid GUID")
	}
	if schema.Pattern != "" {
		pattern := schema.Pattern
		flags := ""
		if strings.Contains(schema.PatternFlags, "i") {
			flags += "i"
		}
		if strings.Contains(schema.PatternFlags, "m") {
			flags += "m"
		}
		if strings.Contains(schema.PatternFlags, "s") {
			flags += "s"
		}
		if flags != "" {
			pattern = "(?" + flags + ")" + pattern
		}
		regex, err := regexp.Compile(pattern)
		if err != nil {
			return nil, validationIssue(path, "invalid_schema", err.Error())
		}
		if !regex.MatchString(text) {
			return nil, validationIssue(path, "invalid_format", "String does not match pattern "+schema.Pattern)
		}
	}
	return text, nil
}

func numberAsFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(string(number), 64)
		return parsed, err == nil
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	default:
		return 0, false
	}
}

func validateNumberValue(schema *protocolSchema, value any, path []any) (any, error) {
	number, ok := numberAsFloat(value)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil, validationIssue(path, "invalid_type", "Expected finite number")
	}
	if schema.Integer {
		const maxSafeInteger = float64(1<<53 - 1)
		if math.Trunc(number) != number || math.Abs(number) > maxSafeInteger {
			return nil, validationIssue(path, "invalid_type", "Expected integer")
		}
	}
	if schema.Minimum != nil && number < *schema.Minimum {
		return nil, validationIssue(path, "too_small", fmt.Sprintf("Expected number >= %v", *schema.Minimum))
	}
	if schema.Maximum != nil && number > *schema.Maximum {
		return nil, validationIssue(path, "too_big", fmt.Sprintf("Expected number <= %v", *schema.Maximum))
	}
	if schema.ExclusiveMinimum != nil && number <= *schema.ExclusiveMinimum {
		return nil, validationIssue(path, "too_small", fmt.Sprintf("Expected number > %v", *schema.ExclusiveMinimum))
	}
	if schema.ExclusiveMaximum != nil && number >= *schema.ExclusiveMaximum {
		return nil, validationIssue(path, "too_big", fmt.Sprintf("Expected number < %v", *schema.ExclusiveMaximum))
	}
	if schema.Integer {
		return int64(number), nil
	}
	return number, nil
}

func sameScalar(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftFloat, leftIsNumber := numberAsFloat(left)
	rightFloat, rightIsNumber := numberAsFloat(right)
	if leftIsNumber || rightIsNumber {
		return leftIsNumber && rightIsNumber && leftFloat == rightFloat
	}
	switch left.(type) {
	case bool, string:
		return left == right
	default:
		return false
	}
}

func validateLiteralValue(expected, value any, path []any) (any, error) {
	if value == nil && expected == nil {
		return nil, nil
	}
	if !sameScalar(expected, value) {
		return nil, validationIssue(path, "invalid_value", fmt.Sprintf("Expected %v", expected))
	}
	return value, nil
}

func validateEnumValue(values []string, value any, path []any) (any, error) {
	text, ok := value.(string)
	if !ok {
		return nil, validationIssue(path, "invalid_value", "Expected one of "+strings.Join(values, " | "))
	}
	for _, allowed := range values {
		if text == allowed {
			return text, nil
		}
	}
	return nil, validationIssue(path, "invalid_value", "Expected one of "+strings.Join(values, " | "))
}

func isJSONValue(value any) bool {
	switch typed := value.(type) {
	case nil, string, bool:
		return true
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		return err == nil && !math.IsNaN(number) && !math.IsInf(number, 0)
	case float64:
		return !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case []any:
		for _, item := range typed {
			if !isJSONValue(item) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, item := range typed {
			if !isJSONValue(item) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (v *protocolValidator) validateArray(schema *protocolSchema, value any, path []any) (any, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, validationIssue(path, "invalid_type", "Expected array")
	}
	if schema.MinItems != nil && len(items) < *schema.MinItems {
		return nil, validationIssue(path, "too_small", fmt.Sprintf("Expected array with at least %d item(s)", *schema.MinItems))
	}
	if schema.MaxItems != nil && len(items) > *schema.MaxItems {
		return nil, validationIssue(path, "too_big", fmt.Sprintf("Expected array with at most %d item(s)", *schema.MaxItems))
	}
	if schema.Items == nil {
		return nil, validationIssue(path, "invalid_schema", "Generated array schema has no items")
	}
	output := make([]any, 0, len(items))
	for index, item := range items {
		parsed, err := v.validateSchema(schema.Items, item, appendPath(path, index))
		if err != nil {
			return nil, err
		}
		output = append(output, parsed)
	}
	return output, nil
}

func (v *protocolValidator) validateRecord(schema *protocolSchema, value any, path []any) (any, error) {
	record, ok := value.(map[string]any)
	if !ok {
		return nil, validationIssue(path, "invalid_type", "Expected object record")
	}
	keys := schema.Keys
	if keys == nil {
		keys = &protocolSchema{Kind: "string"}
	}
	var values protocolSchema
	if len(schema.Values) == 0 || json.Unmarshal(schema.Values, &values) != nil {
		return nil, validationIssue(path, "invalid_schema", "Generated record schema has no values")
	}
	output := make(map[string]any, len(record))
	for key, item := range record {
		keyPath := appendPath(path, key)
		if _, err := v.validateSchema(keys, key, keyPath); err != nil {
			return nil, validationIssue(keyPath, "invalid_key", "Invalid key in record")
		}
		parsed, err := v.validateSchema(&values, item, keyPath)
		if err != nil {
			return nil, err
		}
		output[key] = parsed
	}
	return output, nil
}

func variantTags(contract *protocolContract, name, discriminator string) ([]any, error) {
	target, ok := contract.Types[name]
	if !ok {
		return nil, fmt.Errorf("unknown union variant %s", name)
	}
	if target.Kind != "object" {
		return nil, fmt.Errorf("union variant %s is not an object", name)
	}
	for _, field := range target.Fields {
		if field.Name != discriminator {
			continue
		}
		return schemaTagValues(contract, &field.Type)
	}
	return nil, fmt.Errorf("union variant %s lacks discriminator %s", name, discriminator)
}

func schemaTagValues(contract *protocolContract, schema *protocolSchema) ([]any, error) {
	switch schema.Kind {
	case "literal":
		return []any{schema.Value}, nil
	case "enum":
		var values []string
		if err := json.Unmarshal(schema.Values, &values); err != nil {
			return nil, err
		}
		out := make([]any, 0, len(values))
		for _, value := range values {
			out = append(out, value)
		}
		return out, nil
	case "ref":
		target, ok := contract.Types[schema.Name]
		if !ok {
			return nil, fmt.Errorf("unknown tag ref %s", schema.Name)
		}
		if target.Kind == "literal" {
			return []any{target.Value}, nil
		}
		if target.Kind == "enum" {
			out := make([]any, 0, len(target.Values))
			for _, value := range target.Values {
				out = append(out, value)
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("unsupported discriminator schema kind %s", schema.Kind)
}

func (v *protocolValidator) validateDiscriminatedUnion(target protocolNamedType, value any, path []any) (any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, validationIssue(path, "invalid_type", "Expected object")
	}
	discriminator := object[target.Discriminator]
	for _, rawVariant := range target.Variants {
		var variant protocolSchema
		if err := json.Unmarshal(rawVariant, &variant); err != nil {
			continue
		}
		if variant.Kind != "ref" {
			continue
		}
		tags, err := variantTags(v.contract, variant.Name, target.Discriminator)
		if err != nil {
			continue
		}
		for _, tag := range tags {
			if sameScalar(tag, discriminator) {
				return v.validateNamed(variant.Name, value, path)
			}
		}
	}
	return nil, validationIssue(appendPath(path, target.Discriminator), "invalid_value", "Invalid discriminator value")
}

func (v *protocolValidator) validatePlainUnion(variants []protocolSchema, extraFields []protocolField, value any, path []any) (any, error) {
	var output any
	matched := false
	for index := range variants {
		parsed, err := v.validateSchema(&variants[index], value, path)
		if err == nil {
			output = parsed
			matched = true
			break
		}
	}
	if !matched {
		return nil, validationIssue(path, "invalid_union", "Invalid input")
	}
	if len(extraFields) > 0 {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, validationIssue(path, "invalid_type", "Expected object")
		}
		extraOutput := map[string]any{}
		for _, field := range extraFields {
			if err := v.validateField(field, object, extraOutput, path); err != nil {
				return nil, err
			}
		}
		if resultObject, ok := output.(map[string]any); ok {
			for key, item := range extraOutput {
				resultObject[key] = item
			}
		}
	}
	return output, nil
}

func (v *protocolValidator) validateObject(target protocolNamedType, value any, path []any) (any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, validationIssue(path, "invalid_type", "Expected object")
	}
	fieldNames := make(map[string]struct{}, len(target.Fields))
	for _, field := range target.Fields {
		fieldNames[field.Name] = struct{}{}
	}
	output := map[string]any{}
	if target.UnknownKeys == "passthrough" {
		for key, item := range object {
			output[key] = item
		}
	}
	if target.UnknownKeys == "strict" {
		for key := range object {
			if _, ok := fieldNames[key]; !ok {
				return nil, validationIssue(path, "unrecognized_keys", "Unrecognized key: "+strconv.Quote(key))
			}
		}
	}
	if target.UnknownKeys == "catchall" && target.Catchall != nil {
		for key, item := range object {
			if _, ok := fieldNames[key]; ok {
				continue
			}
			parsed, err := v.validateSchema(target.Catchall, item, appendPath(path, key))
			if err != nil {
				return nil, err
			}
			output[key] = parsed
		}
	}
	for _, field := range target.Fields {
		if err := v.validateField(field, object, output, path); err != nil {
			return nil, err
		}
	}
	return output, nil
}

func (v *protocolValidator) validateField(field protocolField, input, output map[string]any, path []any) error {
	fieldPath := appendPath(path, field.Name)
	value, present := input[field.Name]
	if !present {
		if len(field.Default) > 0 {
			decoded, err := decodeProtocolJSON(field.Default)
			if err != nil {
				return validationIssue(fieldPath, "invalid_schema", err.Error())
			}
			if number, ok := decoded.(json.Number); ok {
				parsed, ok := numberAsFloat(number)
				if !ok {
					return validationIssue(fieldPath, "invalid_schema", "Invalid default number")
				}
				if field.Type.Integer {
					output[field.Name] = int64(parsed)
				} else {
					output[field.Name] = parsed
				}
				return nil
			}
			output[field.Name] = decoded
			return nil
		}
		if field.Optional {
			return nil
		}
		return validationIssue(fieldPath, "invalid_type", "Required field is missing")
	}
	if value == nil {
		if field.Nullable {
			output[field.Name] = nil
			return nil
		}
	}
	parsed, err := v.validateSchema(&field.Type, value, fieldPath)
	if err != nil {
		return err
	}
	output[field.Name] = parsed
	return nil
}
