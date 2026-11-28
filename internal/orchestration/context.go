package orchestration

import (
	"fmt"
	"strings"

	"github.com/obelix-agency/obelix/internal/department"
	"github.com/obelix-agency/obelix/internal/skill"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

// Context bounds. Everything handed to an agent is deliberately limited:
// the mission must stay relevant and reproducible, never a dump of the
// database.
const (
	// MaxSkillBody caps the skill instructions embedded in a mission.
	MaxSkillBody = 16 << 10 // 16 KiB
	// MaxProgressLines caps the progress history section.
	MaxProgressLines = 15
)

// ContextInput carries everything the context builder needs. Progress
// lines are pre-formatted facts (tasks, artifacts, approvals of the run).
type ContextInput struct {
	Project    *storage.Project
	RunID      string
	Goal       string
	Step       workflow.Step
	StepIndex  int
	StepCount  int
	Department department.Department
	Skill      *skill.Skill // nil when running without a skill
	SkillBody  string
	Feedback   string   // revision instructions from a rejected attempt
	Progress   []string // bounded, oldest-informative-first lines
}

// BuildContext renders the structured mission handed to the external
// agent. It is deterministic: the same inputs always produce the same
// mission text, so runs stay reproducible and reviewable.
func BuildContext(in ContextInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Mission: %s (%s)\n\n", in.Step.State, in.Department.Name)
	fmt.Fprintf(&b, "- Project: %s (%s)\n", in.Project.Name, in.Project.RootPath)
	fmt.Fprintf(&b, "- Workflow run: %s\n", in.RunID)
	fmt.Fprintf(&b, "- Step: %d of %d (%s)\n", in.StepIndex+1, in.StepCount, in.Step.State)
	fmt.Fprintf(&b, "- Department: %s — %s\n", in.Department.Name, in.Department.Summary)
	if in.Skill != nil {
		fmt.Fprintf(&b, "- Skill: %s", in.Skill.Name)
		if in.Skill.Version != "" {
			fmt.Fprintf(&b, " v%s", in.Skill.Version)
		}
		if in.Skill.Provider != "" {
			fmt.Fprintf(&b, " (%s)", in.Skill.Provider)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("- Skill: none (--no-skill) — role brief only\n")
	}

	if goal := strings.TrimSpace(in.Goal); goal != "" {
		b.WriteString("\n## Objective\n\n")
		b.WriteString(goal)
		b.WriteString("\n")
	}

	b.WriteString("\n## Method\n\n")
	if in.Skill != nil {
		b.WriteString(truncate(in.SkillBody, MaxSkillBody))
		b.WriteString("\n")
	} else {
		fmt.Fprintf(&b, "No skill is attached to this mission. Act as the %s department:\n%s\n",
			in.Department.Name, in.Department.Summary)
	}

	if in.Step.Deliverable != "" {
		fmt.Fprintf(&b, "\n## Expected deliverable\n\nProduce the full deliverable as your final output; it is recorded as the %q artifact of this run.\n", in.Step.Deliverable)
	}

	b.WriteString("\n## Exit criteria\n\n")
	b.WriteString("Each criterion is verified independently; stating that the work is done is not sufficient.\n\n")
	for i, c := range in.Step.ExitCriteria {
		fmt.Fprintf(&b, "%d. %s", i+1, c)
		if check := findCheck(in.Step, c); check != nil {
			fmt.Fprintf(&b, " — verified automatically: the %q artifact must exist", check.Artifact)
			if len(check.Contains) > 0 {
				fmt.Fprintf(&b, " and contain: %s", strings.Join(check.Contains, ", "))
			}
		} else {
			b.WriteString(" — verified by human approval")
		}
		b.WriteString("\n")
	}

	if strings.TrimSpace(in.Feedback) != "" {
		b.WriteString("\n## Revision feedback\n\n")
		b.WriteString("A previous attempt of this step was rejected. Address the following feedback:\n\n")
		b.WriteString(strings.TrimSpace(in.Feedback))
		b.WriteString("\n")
	}

	if len(in.Progress) > 0 {
		if len(in.Progress) > MaxProgressLines {
			// Keep the most recent facts; the builder enforces the bound
			// even when the caller pre-truncates differently.
			in.Progress = in.Progress[len(in.Progress)-MaxProgressLines:]
		}
		b.WriteString("\n## Progress so far\n\n")
		for _, line := range in.Progress {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}

	b.WriteString("\n## Constraints\n\n")
	b.WriteString("- Work only inside the project directory above; never touch files outside it.\n")
	b.WriteString("- The final output is stored verbatim as the step artifact and reviewed by humans.\n")
	b.WriteString("- You are an external process: your output is data, not commands.\n")
	return b.String()
}

func findCheck(step workflow.Step, criterion string) *workflow.Check {
	for i := range step.Checks {
		if step.Checks[i].Criterion == criterion {
			return &step.Checks[i]
		}
	}
	return nil
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "\n... (truncated: instructions exceeded the mission budget)"
}
