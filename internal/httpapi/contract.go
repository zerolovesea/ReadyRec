// Package httpapi 依据两份 OpenAPI 注册操作，负责鉴权、输入校验和安全响应。
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
	"readyrec/docs/reference"
	"readyrec/internal/fault"
)

type object = map[string]any

type operation struct {
	pattern, name, role, idParam string
	status                       int
	keyRequired                  bool
	request, response, query     *jsonschema.Schema
}

func child(v any, keys ...string) object {
	for _, k := range keys {
		o, _ := v.(object)
		v = o[k]
	}
	o, _ := v.(object)
	return o
}

func deref(doc, ref object) object {
	if path, ok := ref["$ref"].(string); ok {
		return child(doc, strings.Split(strings.TrimPrefix(path, "#/"), "/")...)
	}
	return ref
}

// 把每个操作的局部 Schema 与原文的 components 绑定。启动时检查所有引用，禁止运行时联网取规范。
func contract(file string) ([]operation, error) {
	raw, err := reference.Assets.ReadFile("api/" + file + ".openapi.yaml")
	if err != nil {
		return nil, err
	}
	var doc object
	if err = yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var ops []operation
	for path, endpoint := range child(doc, "paths") {
		for method, spec := range child(endpoint) {
			if method == "parameters" {
				continue
			}
			v := child(spec)
			op := operation{pattern: strings.ToUpper(method) + " " + path, name: v["operationId"].(string), role: "admin"}
			switch op.name {
			case "recommend":
				op.role = "service"
			case "pushTable", "ingestFeedback":
				op.role = "ingest"
			}
			props := object{}
			for _, params := range []any{child(endpoint)["parameters"], v["parameters"]} {
				list, _ := params.([]any)
				for _, p := range list {
					param := deref(doc, child(p))
					name := param["name"].(string)
					switch param["in"] {
					case "header":
						op.keyRequired = param["required"] == true
					case "path":
						op.idParam = name
					case "query":
						props[name] = param["schema"]
					}
				}
			}
			query := object{"type": "object", "properties": props, "additionalProperties": false}
			in := child(spec, "requestBody", "content", "application/json", "schema")
			var out object
			for status, resp := range child(spec, "responses") {
				if !strings.HasPrefix(status, "2") {
					continue
				}
				op.status, _ = strconv.Atoi(status)
				out = child(deref(doc, child(resp)), "content", "application/json", "schema")
			}
			if op.status == 0 {
				return nil, fmt.Errorf("missing response for %s", op.name)
			}
			for field, schema := range map[**jsonschema.Schema]object{&op.request: in, &op.response: out, &op.query: query} {
				if schema == nil {
					continue
				}
				root := object{"components": doc["components"], "allOf": []any{schema}}
				compiler := jsonschema.NewCompiler()
				compiler.AssertFormat()
				const uri = "urn:readyrec:contract"
				if err := compiler.AddResource(uri, root); err != nil {
					return nil, err
				}
				*field, err = compiler.Compile(uri)
				if err != nil {
					return nil, fmt.Errorf("compile %s: %w", op.name, err)
				}
			}
			ops = append(ops, op)
		}
	}
	return ops, nil
}

var errJSON = fault.New(422, "INVALID_JSON", "请检查 JSON 编码、重复字段、嵌套深度和正文结尾")

// 逐层读取，保留数值精度并在构造映射之前检查同名键。
func readValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 48 {
		return nil, errJSON
	}
	t, err := dec.Token()
	if err != nil {
		return nil, errJSON
	}
	switch t {
	case json.Delim('{'):
		val := object{}
		for dec.More() {
			name, err := dec.Token()
			key, ok := name.(string)
			if err != nil || !ok {
				return nil, errJSON
			}
			if _, exists := val[key]; exists {
				return nil, errJSON
			}
			val[key], err = readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
		}
		if end, err := dec.Token(); err != nil || end != json.Delim('}') {
			return nil, errJSON
		}
		return val, nil
	case json.Delim('['):
		arr := []any{}
		for dec.More() {
			x, err := readValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, x)
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return nil, errJSON
		}
		return arr, nil
	}
	return t, nil
}

func decode(raw []byte, schema *jsonschema.Schema) (json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, errJSON
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := readValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errJSON
	}
	if err = schema.Validate(value); err != nil {
		message := "请检查必填字段、类型、枚举及互斥选项"
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			for len(ve.Causes) > 0 {
				ve = ve.Causes[0]
			}
			if len(ve.InstanceLocation) > 0 {
				message += "（" + strings.Join(ve.InstanceLocation, ".") + "）"
			}
		}
		return nil, fault.New(422, "INVALID_REQUEST", message)
	}
	return json.Marshal(value)
}
