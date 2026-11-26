package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/nikolaiht/support-qa/internal/evaluation"
)

// MongoStore keeps evaluations in one collection, keyed by the evaluation's
// idempotency key, so re-running a judgement replaces the earlier result.
type MongoStore struct {
	client *mongo.Client
	coll   *mongo.Collection
}

// OpenMongo connects, verifies the connection and ensures indexes.
func OpenMongo(ctx context.Context, uri, database string) (*MongoStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(5 * time.Second))
	if err != nil {
		return nil, fmt.Errorf("connect mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("ping mongodb: %w", err)
	}
	s := &MongoStore{client: client, coll: client.Database(database).Collection("evaluations")}
	if err := s.ensureIndexes(ctx); err != nil {
		_ = client.Disconnect(context.WithoutCancel(ctx))
		return nil, err
	}
	return s, nil
}

func (s *MongoStore) ensureIndexes(ctx context.Context) error {
	_, err := s.coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		// Reports and calibration read one judge's evaluations in time order.
		{Keys: bson.D{
			{Key: "rubric_id", Value: 1}, {Key: "prompt_id", Value: 1}, {Key: "judge_model", Value: 1},
			{Key: "judge_settings", Value: 1}, {Key: "conversation_at", Value: 1},
		}},
		// Operational queries: how many invalid responses or refusals today.
		{Keys: bson.D{{Key: "outcome", Value: 1}, {Key: "evaluated_at", Value: -1}}},
		{Keys: bson.D{{Key: "conversation_id", Value: 1}}},
	})
	if err != nil {
		return fmt.Errorf("create indexes: %w", err)
	}
	return nil
}

// Save implements Store.
func (s *MongoStore) Save(ctx context.Context, ev evaluation.Evaluation) error {
	_, err := s.coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: ev.ID}}, ev, options.Replace().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("save evaluation %s: %w", ev.ID, err)
	}
	return nil
}

// Get implements Store.
func (s *MongoStore) Get(ctx context.Context, id string) (evaluation.Evaluation, bool, error) {
	var ev evaluation.Evaluation
	err := s.coll.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&ev)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return evaluation.Evaluation{}, false, nil
	}
	if err != nil {
		return evaluation.Evaluation{}, false, fmt.Errorf("get evaluation %s: %w", id, err)
	}
	return normalizeTimes(ev), true, nil
}

// List implements Store.
func (s *MongoStore) List(ctx context.Context, f Filter) ([]evaluation.Evaluation, error) {
	filter := bson.D{}
	for _, kv := range []struct{ key, value string }{
		{"rubric_id", f.Judge.RubricID}, {"prompt_id", f.Judge.PromptID},
		{"judge_model", f.Judge.Model}, {"judge_settings", f.Judge.Settings},
	} {
		if kv.value != "" {
			filter = append(filter, bson.E{Key: kv.key, Value: kv.value})
		}
	}
	cur, err := s.coll.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "conversation_at", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("list evaluations: %w", err)
	}
	var out []evaluation.Evaluation
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("decode evaluations: %w", err)
	}
	for i := range out {
		out[i] = normalizeTimes(out[i])
	}
	return out, nil
}

// Close implements Store.
func (s *MongoStore) Close(ctx context.Context) error {
	return s.client.Disconnect(ctx)
}

// normalizeTimes gives every store the precision of a BSON date
// (milliseconds, UTC), so both implementations return the same values.
func normalizeTimes(ev evaluation.Evaluation) evaluation.Evaluation {
	ev.ConversationAt = ev.ConversationAt.Truncate(time.Millisecond).UTC()
	ev.EvaluatedAt = ev.EvaluatedAt.Truncate(time.Millisecond).UTC()
	return ev
}
