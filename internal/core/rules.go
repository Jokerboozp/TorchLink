package core

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iot-platform/internal/model"
)

func parseHHMM(v string) (int, bool) {
	v = strings.TrimSpace(v)
	if len(v) != 5 || v[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(v[:2])
	m, err2 := strconv.Atoi(v[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// inActiveWindow reports whether now falls within [start, end] ("HH:MM"),
// supporting overnight wrap-around ranges (e.g. "22:00" to "06:00").
// When either bound is unset, the window is unrestricted.
func inActiveWindow(now time.Time, start, end string) bool {
	if strings.TrimSpace(start) == "" || strings.TrimSpace(end) == "" {
		return true
	}
	s, ok1 := parseHHMM(start)
	e, ok2 := parseHHMM(end)
	if !ok1 || !ok2 {
		return true
	}
	cur := now.Hour()*60 + now.Minute()
	if s <= e {
		return cur >= s && cur <= e
	}
	return cur >= s || cur <= e
}

// ruleCovers reports whether a rule's tenant and product scope includes the
// message. Disabled rules stay covered so their open alarms can still recover.
func ruleCovers(rule model.AlarmRule, msg model.StandardMessage) bool {
	return (rule.TenantID == "" || rule.TenantID == msg.TenantID) && (rule.ProductID == "" || rule.ProductID == msg.ProductID)
}

func MatchRule(rule model.AlarmRule, msg model.StandardMessage) bool {
	if !rule.Enabled || !ruleCovers(rule, msg) {
		return false
	}
	if strings.TrimSpace(rule.Expression) != "" {
		matched, err := EvaluateGengineExpression(rule.Expression, msg)
		return err == nil && matched
	}
	if len(rule.Conditions) == 0 {
		return false
	}
	all := !strings.EqualFold(rule.Match, "any")
	for _, c := range rule.Conditions {
		v, ok := fieldValue(msg, c.Field)
		matched := ok && compare(v, c.Operator, c.Value)
		if all && !matched {
			return false
		}
		if !all && matched {
			return true
		}
	}
	return all
}

func ValidateGengineExpression(expression string) error {
	_, err := evaluateGengine(expression, model.StandardMessage{Properties: map[string]any{"temperature": 0.0}, Tags: map[string]string{}, Event: map[string]any{}}, false)
	return err
}

func EvaluateGengineExpression(expression string, msg model.StandardMessage) (bool, error) {
	return evaluateGengine(expression, msg, true)
}

func evaluateGengine(expression string, msg model.StandardMessage, execute bool) (bool, error) {
	compiled, err := compileExpression(expression)
	if err != nil {
		return false, err
	}
	if !execute {
		return false, nil
	}
	val, err := evalExpr(compiled.expr, compiled.byName, msg)
	if err != nil {
		return false, fmt.Errorf("execute rule expression: %w", err)
	}
	if _, missing := val.(missingField); missing {
		return false, nil
	}
	matched, ok := val.(bool)
	if !ok {
		return false, fmt.Errorf("rule expression must evaluate to a boolean, got %T", val)
	}
	return matched, nil
}

// compiledExpression is an expression parsed once: the AST is read-only and
// shared across concurrent message evaluations.
type compiledExpression struct {
	byName map[string]expressionBinding
	expr   ast.Expr
	err    error
}

type expressionBinding struct{ name, kind, field string }

// maxCompiledExpressions bounds the cache; rule edits create new keys and the
// cache is reset when full rather than tracking per-entry use.
const maxCompiledExpressions = 4096

var compiledExpressions = struct {
	sync.RWMutex
	items map[string]*expressionCacheEntry
}{items: map[string]*expressionCacheEntry{}}

// expressionCompiles counts parses so tests can verify cache reuse.
var expressionCompiles atomic.Int64

// compileExpression returns the cached compilation of expression. Invalid
// expressions are cached too so a broken rule is not parsed per message, and
// concurrent first uses wait for one parse.
func compileExpression(expression string) (*compiledExpression, error) {
	expression = strings.TrimSpace(expression)
	compiledExpressions.RLock()
	entry, ok := compiledExpressions.items[expression]
	compiledExpressions.RUnlock()
	if !ok {
		compiledExpressions.Lock()
		if entry, ok = compiledExpressions.items[expression]; !ok {
			if len(compiledExpressions.items) >= maxCompiledExpressions {
				compiledExpressions.items = map[string]*expressionCacheEntry{}
			}
			entry = &expressionCacheEntry{}
			compiledExpressions.items[expression] = entry
		}
		compiledExpressions.Unlock()
	}
	entry.once.Do(func() { entry.value = buildExpression(expression) })
	return entry.value, entry.value.err
}

type expressionCacheEntry struct {
	once  sync.Once
	value *compiledExpression
}

func buildExpression(expression string) *compiledExpression {
	if expression == "" {
		return &compiledExpression{err: fmt.Errorf("expression is empty")}
	}
	if len(expression) > 4096 {
		return &compiledExpression{err: fmt.Errorf("expression exceeds 4096 bytes")}
	}
	rewritten, bindings, err := rewriteExpressionFields(expression)
	if err != nil {
		return &compiledExpression{err: err}
	}
	expressionCompiles.Add(1)
	expr, err := parser.ParseExpr(rewritten)
	if err != nil {
		return &compiledExpression{err: fmt.Errorf("compile rule expression: %w", err)}
	}
	byName := make(map[string]expressionBinding, len(bindings))
	for _, b := range bindings {
		byName[b.name] = b
	}
	if err := validateExpr(expr, byName); err != nil {
		return &compiledExpression{err: fmt.Errorf("compile rule expression: %w", err)}
	}
	if !canEvaluateToBool(expr) {
		return &compiledExpression{err: fmt.Errorf("compile rule expression: expression must evaluate to a boolean")}
	}
	return &compiledExpression{byName: byName, expr: expr}
}

func canEvaluateToBool(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return canEvaluateToBool(e.X)
	case *ast.Ident:
		return true
	case *ast.UnaryExpr:
		return e.Op == token.NOT
	case *ast.BinaryExpr:
		switch e.Op {
		case token.LAND, token.LOR, token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			return true
		default:
			return false
		}
	case *ast.CallExpr:
		return true
	default:
		return false
	}
}

func validateExpr(expr ast.Expr, byName map[string]expressionBinding) error {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return validateExpr(e.X, byName)
	case *ast.Ident:
		if e.Name == "true" || e.Name == "false" {
			return nil
		}
		if _, ok := byName[e.Name]; ok {
			return nil
		}
		return fmt.Errorf("unknown identifier %q", e.Name)
	case *ast.BasicLit:
		switch e.Kind {
		case token.INT, token.FLOAT:
			return nil
		case token.STRING:
			_, err := strconv.Unquote(e.Value)
			return err
		default:
			return fmt.Errorf("unsupported literal %s", e.Value)
		}
	case *ast.UnaryExpr:
		switch e.Op {
		case token.NOT:
			if err := validateExpr(e.X, byName); err != nil {
				return err
			}
			if !canEvaluateToBool(e.X) {
				return fmt.Errorf("logical ! requires boolean operand")
			}
			return nil
		case token.SUB, token.ADD:
			return validateExpr(e.X, byName)
		default:
			return fmt.Errorf("unsupported unary operator %s", e.Op)
		}
	case *ast.BinaryExpr:
		switch e.Op {
		case token.LAND, token.LOR:
			if err := validateExpr(e.X, byName); err != nil {
				return err
			}
			if err := validateExpr(e.Y, byName); err != nil {
				return err
			}
			if !canEvaluateToBool(e.X) || !canEvaluateToBool(e.Y) {
				return fmt.Errorf("%s requires boolean operands", e.Op)
			}
			return nil
		case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ, token.ADD, token.SUB, token.MUL, token.QUO, token.REM:
			if err := validateExpr(e.X, byName); err != nil {
				return err
			}
			return validateExpr(e.Y, byName)
		default:
			return fmt.Errorf("unsupported operator %s", e.Op)
		}
	case *ast.CallExpr:
		ident, ok := e.Fun.(*ast.Ident)
		if !ok || e.Ellipsis.IsValid() {
			return fmt.Errorf("unsupported function call")
		}
		switch ident.Name {
		case "Contains":
			if len(e.Args) != 2 {
				return fmt.Errorf("Contains expects 2 arguments")
			}
		case "Exists":
			if len(e.Args) != 1 {
				return fmt.Errorf("Exists expects 1 argument")
			}
		default:
			return fmt.Errorf("unsupported function %q", ident.Name)
		}
		for _, arg := range e.Args {
			if err := validateExpr(arg, byName); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported expression construct %T", expr)
	}
}

func evalExpr(expr ast.Expr, byName map[string]expressionBinding, msg model.StandardMessage) (any, error) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return evalExpr(e.X, byName, msg)
	case *ast.Ident:
		if e.Name == "true" {
			return true, nil
		}
		if e.Name == "false" {
			return false, nil
		}
		binding := byName[e.Name]
		return lookupBinding(binding, msg), nil
	case *ast.BasicLit:
		switch e.Kind {
		case token.INT:
			if i, err := strconv.ParseInt(e.Value, 0, 64); err == nil {
				return float64(i), nil
			}
			return strconv.ParseFloat(e.Value, 64)
		case token.FLOAT:
			return strconv.ParseFloat(e.Value, 64)
		case token.STRING:
			return strconv.Unquote(e.Value)
		default:
			return nil, fmt.Errorf("unsupported literal %s", e.Value)
		}
	case *ast.UnaryExpr:
		v, err := evalExpr(e.X, byName, msg)
		if err != nil {
			return nil, err
		}
		if _, missing := v.(missingField); missing {
			if e.Op == token.NOT {
				return false, nil
			}
			return missingField{}, nil
		}
		switch e.Op {
		case token.NOT:
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("logical ! requires boolean operand")
			}
			return !b, nil
		case token.SUB:
			n, ok := exprNumber(v)
			if !ok {
				return nil, fmt.Errorf("unary - requires numeric operand")
			}
			return -n, nil
		case token.ADD:
			n, ok := exprNumber(v)
			if !ok {
				return nil, fmt.Errorf("unary + requires numeric operand")
			}
			return n, nil
		}
	case *ast.BinaryExpr:
		if e.Op == token.LAND {
			lv, err := evalExpr(e.X, byName, msg)
			if err != nil {
				return nil, err
			}
			if _, missing := lv.(missingField); missing {
				return false, nil
			}
			lb, ok := lv.(bool)
			if !ok {
				return nil, fmt.Errorf("&& requires boolean operands")
			}
			if !lb {
				return false, nil
			}
			rv, err := evalExpr(e.Y, byName, msg)
			if err != nil {
				return nil, err
			}
			if _, missing := rv.(missingField); missing {
				return false, nil
			}
			rb, ok := rv.(bool)
			if !ok {
				return nil, fmt.Errorf("&& requires boolean operands")
			}
			return rb, nil
		}
		if e.Op == token.LOR {
			lv, err := evalExpr(e.X, byName, msg)
			if err != nil {
				return nil, err
			}
			var lb bool
			if _, missing := lv.(missingField); !missing {
				var ok bool
				lb, ok = lv.(bool)
				if !ok {
					return nil, fmt.Errorf("|| requires boolean operands")
				}
			}
			if lb {
				return true, nil
			}
			rv, err := evalExpr(e.Y, byName, msg)
			if err != nil {
				return nil, err
			}
			if _, missing := rv.(missingField); missing {
				return false, nil
			}
			rb, ok := rv.(bool)
			if !ok {
				return nil, fmt.Errorf("|| requires boolean operands")
			}
			return rb, nil
		}
		lv, err := evalExpr(e.X, byName, msg)
		if err != nil {
			return nil, err
		}
		rv, err := evalExpr(e.Y, byName, msg)
		if err != nil {
			return nil, err
		}
		return evalBinaryOp(e.Op, lv, rv)
	case *ast.CallExpr:
		ident := e.Fun.(*ast.Ident)
		switch ident.Name {
		case "Contains":
			v0, err := evalExpr(e.Args[0], byName, msg)
			if err != nil {
				return nil, err
			}
			v1, err := evalExpr(e.Args[1], byName, msg)
			if err != nil {
				return nil, err
			}
			if isMissing(v0) || isMissing(v1) {
				return false, nil
			}
			return strings.Contains(fmt.Sprint(v0), fmt.Sprint(v1)), nil
		case "Exists":
			v0, err := evalExpr(e.Args[0], byName, msg)
			if err != nil {
				return nil, err
			}
			if isMissing(v0) {
				return false, nil
			}
			_, ok := fieldValue(msg, fmt.Sprint(v0))
			return ok, nil
		}
	}
	return nil, fmt.Errorf("unsupported expression")
}

// missingField distinguishes an absent telemetry field from a reported zero
// value so low-threshold or inequality rules do not false-alarm on partial
// payloads (such as heartbeats).
type missingField struct{}

func isMissing(v any) bool {
	_, ok := v.(missingField)
	return ok
}

func lookupBinding(binding expressionBinding, msg model.StandardMessage) any {
	switch binding.kind {
	case "Properties":
		if v, ok := msg.Properties[binding.field]; ok {
			return v
		}
	case "Event":
		if v, ok := msg.Event[binding.field]; ok {
			return v
		}
	case "Tags":
		if v, ok := msg.Tags[binding.field]; ok {
			return v
		}
	}
	return missingField{}
}

func exprNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case int16:
		return float64(x), true
	case int8:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint64:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint8:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func evalBinaryOp(op token.Token, lv, rv any) (any, error) {
	if isMissing(lv) || isMissing(rv) {
		switch op {
		case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			return false, nil
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM:
			return missingField{}, nil
		}
	}
	lf, lok := exprNumber(lv)
	rf, rok := exprNumber(rv)
	switch op {
	case token.ADD:
		if lok && rok {
			return lf + rf, nil
		}
		ls, lsOK := lv.(string)
		rs, rsOK := rv.(string)
		if lsOK && rsOK {
			return ls + rs, nil
		}
		return nil, fmt.Errorf("+ requires two numbers or two strings")
	case token.SUB:
		if !lok || !rok {
			return nil, fmt.Errorf("- requires numeric operands")
		}
		return lf - rf, nil
	case token.MUL:
		if !lok || !rok {
			return nil, fmt.Errorf("* requires numeric operands")
		}
		return lf * rf, nil
	case token.QUO:
		if !lok || !rok {
			return nil, fmt.Errorf("/ requires numeric operands")
		}
		if rf == 0 {
			return nil, fmt.Errorf("division by zero")
		}
		return lf / rf, nil
	case token.REM:
		if !lok || !rok {
			return nil, fmt.Errorf("%% requires numeric operands")
		}
		if rf == 0 {
			return nil, fmt.Errorf("modulo by zero")
		}
		return math.Mod(lf, rf), nil
	case token.EQL, token.NEQ:
		var eq bool
		switch {
		case lok && rok:
			eq = lf == rf
		default:
			lb, lbOK := lv.(bool)
			rb, rbOK := rv.(bool)
			ls, lsOK := lv.(string)
			rs, rsOK := rv.(string)
			switch {
			case lbOK && rbOK:
				eq = lb == rb
			case lsOK && rsOK:
				eq = ls == rs
			default:
				eq = false
			}
		}
		if op == token.NEQ {
			return !eq, nil
		}
		return eq, nil
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		if lok && rok {
			switch op {
			case token.LSS:
				return lf < rf, nil
			case token.LEQ:
				return lf <= rf, nil
			case token.GTR:
				return lf > rf, nil
			default:
				return lf >= rf, nil
			}
		}
		ls, lsOK := lv.(string)
		rs, rsOK := rv.(string)
		if lsOK && rsOK {
			switch op {
			case token.LSS:
				return ls < rs, nil
			case token.LEQ:
				return ls <= rs, nil
			case token.GTR:
				return ls > rs, nil
			default:
				return ls >= rs, nil
			}
		}
		return false, nil
	}
	return nil, fmt.Errorf("unsupported operator %s", op)
}

var expressionField = regexp.MustCompile(`^(Properties|Tags|Event)\s*\[\s*(?:"([A-Za-z0-9_.-]+)"|'([A-Za-z0-9_.-]+)')\s*\]`)

// Scan strings before identifiers so quoted business data is neither rejected
// as a keyword nor rewritten as a field reference. Bind full field identities
// to unique names; punctuation normalization would alias a-b, a_b and a.b.
func rewriteExpressionFields(expression string) (string, []expressionBinding, error) {
	bound := map[string]string{}
	bindings := []expressionBinding{}
	var out strings.Builder
	for i := 0; i < len(expression); {
		ch := expression[i]
		if ch == '"' || ch == '\'' {
			quoted, next, err := scanStringLiteral(expression, i)
			if err != nil {
				return "", nil, err
			}
			out.WriteString(quoted)
			i = next
			continue
		}
		if strings.ContainsRune("{};", rune(ch)) {
			return "", nil, fmt.Errorf("expression contains forbidden token %q", string(ch))
		}
		if !expressionIdentifier(ch) || ch >= '0' && ch <= '9' {
			out.WriteByte(ch)
			i++
			continue
		}
		parts := expressionField.FindStringSubmatch(expression[i:])
		if parts == nil {
			end := i + 1
			for end < len(expression) && expressionIdentifier(expression[end]) {
				end++
			}
			tokenText := expression[i:end]
			switch strings.ToLower(tokenText) {
			case "rule", "begin", "end", "import", "exec", "system":
				return "", nil, fmt.Errorf("expression contains forbidden token %q", tokenText)
			}
			out.WriteString(tokenText)
			i = end
			continue
		}
		field := parts[2]
		if field == "" {
			field = parts[3]
		}
		key := parts[1] + "\x00" + field
		name, exists := bound[key]
		if !exists {
			name = "iotField" + strconv.Itoa(len(bound))
			bound[key] = name
			bindings = append(bindings, expressionBinding{name: name, kind: parts[1], field: field})
		}
		out.WriteString(name)
		i += len(parts[0])
	}
	return out.String(), bindings, nil
}

// scanStringLiteral scans a double- or single-quoted string starting at start
// and returns a normalized Go double-quoted literal for go/parser.
func scanStringLiteral(s string, start int) (string, int, error) {
	quote := s[start]
	var raw strings.Builder
	for i := start + 1; i < len(s); {
		c := s[i]
		if c == '\\' {
			if i+1 >= len(s) {
				return "", 0, fmt.Errorf("unterminated expression string")
			}
			esc := s[i+1]
			switch esc {
			case '\\', '"', '\'':
				raw.WriteByte(esc)
			case 'n':
				raw.WriteByte('\n')
			case 'r':
				raw.WriteByte('\r')
			case 't':
				raw.WriteByte('\t')
			default:
				raw.WriteByte('\\')
				raw.WriteByte(esc)
			}
			i += 2
			continue
		}
		if c == quote {
			if quote == '"' && i+1 < len(s) && s[i+1] == '"' {
				raw.WriteByte('"')
				i += 2
				continue
			}
			return strconv.Quote(raw.String()), i + 1, nil
		}
		raw.WriteByte(c)
		i++
	}
	return "", 0, fmt.Errorf("unterminated expression string")
}

func expressionIdentifier(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_'
}

func MatchConditions(conditions []model.RuleCondition, msg model.StandardMessage) bool {
	if len(conditions) == 0 {
		return false
	}
	for _, c := range conditions {
		v, ok := fieldValue(msg, c.Field)
		if !ok || !compare(v, c.Operator, c.Value) {
			return false
		}
	}
	return true
}

func fieldValue(msg model.StandardMessage, path string) (any, bool) {
	if strings.HasPrefix(path, "properties.") {
		v, ok := msg.Properties[strings.TrimPrefix(path, "properties.")]
		return v, ok
	}
	if strings.HasPrefix(path, "tags.") {
		v, ok := msg.Tags[strings.TrimPrefix(path, "tags.")]
		return v, ok
	}
	if strings.HasPrefix(path, "event.") {
		v, ok := msg.Event[strings.TrimPrefix(path, "event.")]
		return v, ok
	}
	if v, ok := msg.Properties[path]; ok {
		return v, true
	}
	if v, ok := msg.Tags[path]; ok {
		return v, true
	}
	if v, ok := msg.Event[path]; ok {
		return v, true
	}
	return nil, false
}

func compare(a any, op string, b any) bool {
	op = strings.ToLower(strings.TrimSpace(op))
	if op == "exists" {
		return a != nil
	}
	if op == "contains" {
		return strings.Contains(fmt.Sprint(a), fmt.Sprint(b))
	}
	if op == "in" {
		rv := reflect.ValueOf(b)
		if rv.Kind() == reflect.Slice {
			for i := 0; i < rv.Len(); i++ {
				if compare(a, "eq", rv.Index(i).Interface()) {
					return true
				}
			}
		}
		return false
	}
	af, aok := asFloat(a)
	bf, bok := asFloat(b)
	if aok && bok {
		switch op {
		case ">", "gt":
			return af > bf
		case ">=", "gte":
			return af >= bf
		case "<", "lt":
			return af < bf
		case "<=", "lte":
			return af <= bf
		case "!=", "ne":
			return af != bf
		default:
			return af == bf
		}
	}
	as := strings.ToLower(fmt.Sprint(a))
	bs := strings.ToLower(fmt.Sprint(b))
	switch op {
	case ">", "gt":
		return as > bs
	case ">=", "gte":
		return as >= bs
	case "<", "lt":
		return as < bs
	case "<=", "lte":
		return as <= bs
	case "!=", "ne":
		return as != bs
	default:
		return as == bs
	}
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		n, e := strconv.ParseFloat(x, 64)
		return n, e == nil
	}
	return 0, false
}
