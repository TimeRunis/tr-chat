// Package role defines group permissions shared by group and message services.
package role

const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

func CanManage(actor string) bool { return actor == Owner || actor == Admin }
