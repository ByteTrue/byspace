package providers

import (
	"strings"

	"golang.org/x/net/html"
)

type ompHTMLField struct {
	name, label, kind, value, placeholder string
	multi                                 bool
	required                              bool
	options                               []map[string]any
}

// mapOMPHTMLForm turns named OMP controls into question-card fields and preserves option values.
func mapOMPHTMLForm(source string) ([]any, map[string]map[string]string, bool) {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return nil, nil, false
	}
	root := findOMPHTMLForm(doc)
	if root == nil {
		return nil, nil, false
	}
	fields := make([]ompHTMLField, 0)
	groups := map[string]int{}
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "input":
				name := htmlAttr(node, "name")
				typ := strings.ToLower(htmlAttr(node, "type"))
				if typ == "" {
					typ = "text"
				}
				if name != "" && typ != "hidden" && typ != "submit" && typ != "button" && typ != "reset" && typ != "file" {
					label := htmlAttr(node, "aria-label")
					if label == "" {
						label = ompHTMLLabel(node)
					}
					value := htmlAttr(node, "value")
					if typ == "radio" || typ == "checkbox" {
						index, ok := groups[name]
						if !ok {
							index = len(fields)
							groups[name] = index
							fields = append(fields, ompHTMLField{name: name, label: label, kind: typ, multi: typ == "checkbox", required: hasOMPHTMLAttr(node, "required")})
						}
						if label == "" {
							label = value
						}
						if value == "" {
							value = "on"
						}
						fields[index].required = fields[index].required || hasOMPHTMLAttr(node, "required")
						fields[index].options = append(fields[index].options, map[string]any{"label": label, "checked": hasOMPHTMLAttr(node, "checked"), "value": value, "disabled": hasOMPHTMLAttr(node, "disabled")})
					} else {
						fields = append(fields, ompHTMLField{name: name, label: label, kind: "text", value: value, placeholder: htmlAttr(node, "placeholder"), required: hasOMPHTMLAttr(node, "required")})
					}
				}
			case "textarea":
				name := htmlAttr(node, "name")
				if name != "" {
					label := htmlAttr(node, "aria-label")
					if label == "" {
						label = ompHTMLLabel(node)
					}
					fields = append(fields, ompHTMLField{name: name, label: label, kind: "text", value: ompHTMLText(node), placeholder: htmlAttr(node, "placeholder"), required: hasOMPHTMLAttr(node, "required")})
				}
			case "select":
				name := htmlAttr(node, "name")
				if name != "" {
					label := htmlAttr(node, "aria-label")
					if label == "" {
						label = ompHTMLLabel(node)
					}
					f := ompHTMLField{name: name, label: label, kind: "select", multi: hasOMPHTMLAttr(node, "multiple"), required: hasOMPHTMLAttr(node, "required")}
					ompHTMLOptions(node, &f.options)
					if !f.multi {
						selected := false
						for _, o := range f.options {
							if o["checked"] == true {
								selected = true
							}
						}
						if !selected {
							for _, o := range f.options {
								if o["disabled"] != true {
									o["checked"] = true
									break
								}
							}
						}
					}
					fields = append(fields, f)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(root)
	questions := make([]any, 0, len(fields))
	values := map[string]map[string]string{}
	seen := map[string]bool{}
	for _, field := range fields {
		if field.name == "" || seen[field.name] {
			continue
		}
		seen[field.name] = true
		if field.label == "" {
			field.label = field.name
		}
		if field.kind == "checkbox" && len(field.options) == 1 {
			field.multi = false
		}
		q := map[string]any{"id": field.name, "header": field.name, "question": field.label, "multiSelect": field.multi, "allowEmpty": !field.required, "options": []any{}}
		if field.kind == "text" {
			if field.placeholder != "" {
				q["placeholder"] = field.placeholder
			}
			if field.value == "" && !field.required {
				q["submitOnDismiss"] = true
			}
			if field.value != "" {
				q["options"] = []any{map[string]any{"label": field.value, "description": "Default"}}
				q["allowOther"] = true
				q["allowEmpty"] = true
				values[field.name] = map[string]string{field.value: field.value}
			}
		} else {
			mappedOptions := make([]any, 0, len(field.options))
			values[field.name] = map[string]string{}
			for _, option := range field.options {
				if option["disabled"] == true {
					continue
				}
				label := stringValue(option["label"])
				value := stringValue(option["value"])
				mapped := map[string]any{"label": label}
				if option["checked"] == true {
					mapped["description"] = "Default"
					q["allowEmpty"] = true
				}
				mappedOptions = append(mappedOptions, mapped)
				values[field.name][label] = value
			}
			q["options"] = mappedOptions
		}
		questions = append(questions, q)
	}
	return questions, values, len(questions) > 0
}
func findOMPHTMLForm(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.Data == "form" {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findOMPHTMLForm(c); f != nil {
			return f
		}
	}
	return nil
}
func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func hasOMPHTMLAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}
func ompHTMLLabel(n *html.Node) string {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == "label" {
			return ompHTMLText(p)
		}
		if p.Type == html.ElementNode && p.Data == "form" {
			break
		}
	}
	return ""
}
func ompHTMLText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}
func ompHTMLOptions(n *html.Node, out *[]map[string]any) {
	if n.Type == html.ElementNode && n.Data == "option" {
		label := ompHTMLText(n)
		value := htmlAttr(n, "value")
		if value == "" {
			value = label
		}
		*out = append(*out, map[string]any{"label": label, "value": value, "checked": hasOMPHTMLAttr(n, "selected"), "disabled": hasOMPHTMLAttr(n, "disabled")})
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		ompHTMLOptions(c, out)
	}
}
