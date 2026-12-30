package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type XraySubscription struct{ ent.Schema }

func (XraySubscription) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "xray_subscriptions"}}
}

func (XraySubscription) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").MaxLen(100),
		field.Text("source_hash").Unique(),
		field.Text("source_cipher").Sensitive(),
		field.Time("refreshed_at").Default(time.Now).
			SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.Time("next_refresh").Default(func() time.Time { return time.Now().Add(6 * time.Hour) }).
			SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.Bool("failed").Default(false),
	}
}

func (XraySubscription) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("nodes", XrayNode.Type).Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}
