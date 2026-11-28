package core

// ApprovalCategories lists the canonical approval categories Obelix knows.
// It is the single source of truth consumed by configuration validation and
// by any code that must reason about protected categories.
var ApprovalCategories = []string{
	"architecture",
	"scope_changes",
	"deployment",
	"publishing",
	"destructive_operations",
}

// IsApprovalCategory reports whether name is a canonical approval category.
func IsApprovalCategory(name string) bool {
	for _, c := range ApprovalCategories {
		if c == name {
			return true
		}
	}
	return false
}
