data "netactuate_iam_team_members" "all" {}

output "team" {
  value = { for m in data.netactuate_iam_team_members.all.members : m.email => m.sub_id }
}
