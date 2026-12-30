package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// XrayNode shares its primary key with proxies. The SQL migration owns
// the cascading foreign key. Supply the existing proxy ID via SetID.
type XrayNode struct{ ent.Schema }

func (XrayNode) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "xray_nodes"}}
}

func (XrayNode) Fields() []ent.Field {
	increment := false
	return []ent.Field{
		field.Int64("id").StorageKey("proxy_id").Positive().
			Annotations(entsql.Annotation{Incremental: &increment}),
		field.Int64("subscription_id").Optional().Nillable(),
		field.Text("node_key"),
		field.Text("link_cipher").Sensitive(),
		field.Int64("revision").Default(1),
	}
}

func (XrayNode) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("subscription", XraySubscription.Type).
			Ref("nodes").Field("subscription_id").Unique(),
	}
}

func (XrayNode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("subscription_id", "node_key").StorageKey("idx_xray_nodes_source"),
	}
}
