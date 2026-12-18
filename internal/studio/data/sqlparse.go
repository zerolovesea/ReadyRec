package data

import (
	"regexp"
	"strings"
)

// Scalar SQL has exactly one virtual relation, "input". X and Y are the
// operator's two explicitly connected ports. The grammar has no database,
// filenames, relation lookup, arbitrary function dispatch or string literals.
// Neither the original expression nor a reconstructed query goes to a driver.
const (
	maxSQLBytes      = 1024
	maxSQLTokens     = 128
	maxSQLDepth      = 16
	maxSQLParameters = 8
)

var (
	lexeme     = regexp.MustCompile(`^(?:[ \t\r\n]+|--|/\*|\*/|:?[A-Za-z][A-Za-z0-9_]*|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[Ee][+-]?[0-9]+)?|<=|>=|<>|!=|[+*/.<>=(),-])`)
	precedence = map[string]int{
		"OR": 1, "AND": 2,
		"=": 3, "!=": 3, "<>": 3, "<": 3, ">": 3, "<=": 3, ">=": 3, "IS": 3,
		"+": 4, "-": 4, "*": 5, "/": 5,
	}
	arities = map[string]int{
		"ABS": 1, "ROUND": 1, "FLOOR": 1, "CEIL": 1, "SQRT": 1, "LN": 1, "EXP": 1,
		"LEAST": 2, "GREATEST": 2, "NULLIF": 2, "POWER": 2,
		"COALESCE": -1,
	}
)

type sqlToken struct {
	op, raw   string
	line, col int
}

func (t sqlToken) problem(message string) error {
	return invalid("SQL 第 %d 行第 %d 列，%s", t.line, t.col, message)
}

func scanSQL(input string) ([]sqlToken, error) {
	if len(input) > maxSQLBytes {
		return nil, invalid("SQL 表达式最多 1024 字节")
	}
	tokens := []sqlToken{}
	line, col := 1, 1
	for input != "" {
		raw := lexeme.FindString(input)
		token := sqlToken{raw: raw, op: strings.ToUpper(raw), line: line, col: col}
		if raw == "" || raw == "--" || raw == "/*" || raw == "*/" {
			return nil, token.problem("不支持此符号、注释或多条语句")
		}
		input = input[len(raw):]
		for _, ch := range raw {
			if ch == '\n' {
				line++
				col = 1
			} else {
				col++
			}
		}
		first := raw[0]
		switch {
		case first == ' ' || first == '\t' || first == '\r' || first == '\n':
			continue
		case first == ':':
			token.op = "#param"
		case first >= '0' && first <= '9' || first == '.' && len(raw) > 1:
			token.op = "#number"
		}
		if len(tokens) >= maxSQLTokens {
			return nil, token.problem("表达式超过 128 个词元，请拆分为多个节点")
		}
		tokens = append(tokens, token)
	}
	return append(tokens, sqlToken{op: "#end", line: line, col: col}), nil
}

type sqlExpr struct {
	sqlToken
	args      []*sqlExpr
	value     float64
	predicate bool
}
type sqlParser struct {
	tokens     []sqlToken
	pos, depth int
	params     map[string]*float64
	used       map[string]bool
	ports      map[string]bool
	err        error
}

func compileSQL(n Node) (*sqlExpr, error) {
	if len(n.Parameters) > maxSQLParameters {
		return nil, invalid("SQL 最多绑定 8 个数值参数")
	}
	tokens, err := scanSQL(n.Expression)
	if err != nil {
		return nil, err
	}
	p := sqlParser{tokens: tokens, params: n.Parameters, used: map[string]bool{}, ports: map[string]bool{}}
	query := p.take("SELECT")
	root := p.expr(1)
	if query {
		p.require("FROM")
		p.require("INPUT")
	}
	if p.err != nil {
		return nil, p.err
	}
	if p.peek().op != "#end" {
		return nil, p.peek().problem("仅支持一个标量表达式或 SELECT 表达式 FROM input")
	}
	if root.predicate {
		return nil, root.problem("布尔判断请用 CASE WHEN 转成数值")
	}
	if !p.ports["X"] {
		return nil, invalid("SQL 需要使用已连接的输入 X")
	}
	if p.ports["Y"] != (n.Other != "") {
		return nil, invalid("SQL 中的 Y 必须与第二个输入端口一致")
	}
	if len(p.used) != len(n.Parameters) {
		return nil, invalid("存在未使用的 SQL 参数，请移除多余绑定")
	}
	return root, nil
}

func (p *sqlParser) peek() sqlToken { return p.tokens[p.pos] }
func (p *sqlParser) take(op string) bool {
	if p.err != nil || p.peek().op != op {
		return false
	}
	p.pos++
	return true
}
func (p *sqlParser) require(op string) {
	if !p.take(op) {
		p.reject(p.peek(), "需要 "+op)
	}
}
func (p *sqlParser) reject(at sqlToken, why string) {
	if p.err == nil {
		p.err = at.problem(why)
	}
}

// Precedence climbing produces a typed numeric or predicate tree. Predicates
// are only valid in CASE conditions and as operands of boolean connectives.
func (p *sqlParser) expr(minLevel int) *sqlExpr {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxSQLDepth {
		p.reject(p.peek(), "表达式嵌套超过 16 层")
	}
	if p.err != nil {
		return &sqlExpr{}
	}
	left := p.primary()
	for p.err == nil {
		op := p.peek()
		level := precedence[op.op]
		if level < minLevel {
			break
		}
		p.pos++
		next := &sqlExpr{sqlToken: op, args: []*sqlExpr{left}, predicate: level <= 3}
		if op.op == "IS" {
			if p.take("NOT") {
				next.op = "IS NOT"
			}
			p.require("NULL")
		} else {
			right := p.expr(level + 1)
			boolean := level < 3
			if left.predicate != boolean || right.predicate != boolean {
				p.reject(op, "运算两侧的数值或布尔类型不匹配")
			}
			next.args = append(next.args, right)
		}
		left = next
	}
	return left
}

func (p *sqlParser) primary() *sqlExpr {
	token := p.peek()
	n := &sqlExpr{sqlToken: token}
	if token.op == "#end" {
		p.reject(token, "表达式不完整")
		return n
	}
	p.pos++
	switch token.op {
	case "(":
		n = p.expr(1)
		p.require(")")
	case "+", "-", "NOT":
		n.predicate = token.op == "NOT"
		level := 6
		if n.predicate {
			level = 3
		}
		arg := p.expr(level)
		if arg.predicate != n.predicate {
			p.reject(token, "一元运算的输入类型不匹配")
		}
		n.args = []*sqlExpr{arg}
	case "#number":
		value, ok := number(token.raw)
		if !ok {
			p.reject(token, "数值超出范围")
		}
		n.value = value
	case "#param":
		name := token.raw[1:]
		v := p.params[name]
		if len(name) > 32 || v == nil || !finiteScalar(*v) {
			p.reject(token, "请为该参数绑定有限数值，参数名最多 32 个字符")
			break
		}
		p.used[name] = true
		n.value = *v
	case "NULL":
	case "INPUT":
		p.require(".")
		field := p.peek()
		if !p.take("X") && !p.take("Y") {
			p.reject(field, "input 只包含 X 和已绑定的 Y")
			break
		}
		n.op = field.op
		p.ports[field.op] = true
	case "X", "Y":
		p.ports[token.op] = true
	case "CASE":
		p.require("WHEN")
		cond := p.expr(1)
		p.require("THEN")
		yes := p.expr(1)
		p.require("ELSE")
		no := p.expr(1)
		p.require("END")
		if !cond.predicate || yes.predicate || no.predicate {
			p.reject(token, "CASE 需要布尔条件及两个数值分支")
		}
		n.args = []*sqlExpr{cond, yes, no}
	default:
		want, ok := arities[token.op]
		if !ok {
			p.reject(token, "未知字段或函数，只能引用 X、Y 和命名参数")
			break
		}
		p.require("(")
		for p.err == nil {
			arg := p.expr(1)
			if arg.predicate {
				p.reject(token, "函数只接受数值参数")
			}
			n.args = append(n.args, arg)
			if !p.take(",") {
				break
			}
		}
		p.require(")")
		if want > 0 && len(n.args) != want || want < 0 && (len(n.args) < 2 || len(n.args) > 8) {
			p.reject(token, "函数参数数量不正确")
		}
	}
	return n
}
