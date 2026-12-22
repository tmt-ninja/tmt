package storage

import (
	"context"
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ReadEvaluators returns the user's commands by name, and the default if one
// is set. A default can name a built-in evaluator, which is not stored.
func (s *Storage) ReadEvaluators(ctx context.Context) (custom []core.CustomEvaluator, chosen *core.EvaluatorChoice, err error) {
	err = s.transact(ctx, true, func(r records) error {
		custom, err = scanRows(r, "SELECT name,argv FROM evaluators ORDER BY name", func(row scanner) (one core.CustomEvaluator, err error) {
			var argv string
			if err := row.Scan(&one.Name, &argv); err != nil {
				return one, err
			}
			return one, json.Unmarshal([]byte(argv), &one.Argv)
		})
		if err != nil {
			return err
		}
		var choice core.EvaluatorChoice
		err = r.one("SELECT name,COALESCE(model,''),COALESCE(effort,'') FROM evaluator_default WHERE id=1").Scan(&choice.Name, &choice.Model, &choice.Effort)
		if isNoRows(err) {
			return nil
		}
		chosen = &choice
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return custom, chosen, nil
}

// AddEvaluator stores a new command. A stored one is never replaced in place.
func (s *Storage) AddEvaluator(ctx context.Context, evaluator core.CustomEvaluator) error {
	if reason := core.InvalidCustomEvaluator(evaluator); reason != "" {
		return requestFailure("EVALUATOR_INVALID", reason, 1)
	}
	argv, err := json.Marshal(evaluator.Argv)
	if err != nil {
		return err
	}
	return s.transact(ctx, false, func(r records) error {
		added, err := affectedOne(r.exec("INSERT INTO evaluators(name,argv) VALUES(?,?) ON CONFLICT(name) DO NOTHING", evaluator.Name, string(argv)))
		if err == nil && !added {
			return requestFailure("EVALUATOR_EXISTS", "An evaluator with this name exists. Remove it first, or use another name.", 5)
		}
		return err
	})
}

// RemoveEvaluator deletes a command. A default that named it is cleared: TMT
// never puts another one in its place.
func (s *Storage) RemoveEvaluator(ctx context.Context, name string) (wasDefault bool, err error) {
	err = s.transact(ctx, false, func(r records) error {
		removed, err := affectedOne(r.exec("DELETE FROM evaluators WHERE name=?", name))
		if err != nil {
			return err
		}
		if !removed {
			return requestFailure("EVALUATOR_NOT_FOUND", "No evaluator of yours has this name.", 3)
		}
		wasDefault, err = affectedOne(r.exec("DELETE FROM evaluator_default WHERE name=?", name))
		return err
	})
	return wasDefault, err
}

// SetDefaultEvaluator records the user's choice. builtIn says that a driver
// provides it; any other name must be a stored command.
func (s *Storage) SetDefaultEvaluator(ctx context.Context, choice core.EvaluatorChoice, builtIn bool) error {
	return s.transact(ctx, false, func(r records) error {
		var known bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM evaluators WHERE name=?)", choice.Name).Scan(&known); err != nil {
			return err
		}
		if !known && !builtIn {
			return requestFailure("EVALUATOR_NOT_FOUND", "No evaluator has this name.", 3)
		}
		_, err := r.exec(`INSERT INTO evaluator_default(id,name,model,effort) VALUES(1,?1,NULLIF(?2,''),NULLIF(?3,''))
			ON CONFLICT(id) DO UPDATE SET name=excluded.name,model=excluded.model,effort=excluded.effort`, choice.Name, choice.Model, choice.Effort)
		return err
	})
}
