// Package role defines group permissions shared by group and message services.
package role

const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

func CanManage(actor string) bool { return actor == Owner || actor == Admin }

// CanRecallOthers applies only to messages sent by another group member.
func CanRecallOthers(actor, sender string) bool {
	return (sender == Member && CanManage(actor)) || (sender == Admin && actor == Owner)
}
