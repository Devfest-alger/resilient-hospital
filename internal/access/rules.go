package access

import (
	_ "embed"
	"errors"
	"fmt"

	"github.com/cedar-policy/cedar-go"
	"github.com/cedar-policy/cedar-go/x/exp/ast"
	"github.com/cedar-policy/cedar-go/x/exp/schema"
	"github.com/cedar-policy/cedar-go/x/exp/schema/validate"
)

var (
	//go:embed rules.cedar
	rulesText []byte
	//go:embed rules.cedarschema
	schemaText []byte
)

// rules are Cedar rules that passed the check against the schema.
type rules struct {
	set       *cedar.PolicySet
	validator *validate.Validator
}

func loadRules(text []byte) (*rules, error) {
	var s schema.Schema
	s.SetFilename("rules.cedarschema")
	if err := s.UnmarshalCedar(schemaText); err != nil {
		return nil, fmt.Errorf("access: schema: %w", err)
	}
	resolved, err := s.Resolve()
	if err != nil {
		return nil, fmt.Errorf("access: schema: %w", err)
	}
	set, err := cedar.NewPolicySetFromBytes("rules.cedar", text)
	if err != nil {
		return nil, fmt.Errorf("access: rules: %w", err)
	}
	r := &rules{set, validate.New(resolved)}
	n := 0
	for id, p := range set.All() {
		if err := r.validator.Policy(string(id), (*ast.Policy)(p.AST())); err != nil {
			return nil, fmt.Errorf("access: rule %s: %w", id, err)
		}
		n++
	}
	if n == 0 {
		return nil, errors.New("access: there are no rules")
	}
	return r, nil
}

// allows returns nil only if a rule permits the request and no rule failed.
// Cedar skips a rule that fails, so a broken "forbid" would open the door.
func (r *rules) allows(entities cedar.EntityMap, req cedar.Request) error {
	if err := r.validator.Entities(entities); err != nil {
		return fmt.Errorf("invalid entities: %w", err)
	}
	if err := r.validator.Request(req); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	decision, d := cedar.Authorize(r.set, entities, req)
	if len(d.Errors) > 0 {
		return fmt.Errorf("a rule failed: %s", d.Errors[0].String())
	}
	if decision != cedar.Allow {
		return errors.New("no rule permits it")
	}
	return nil
}
