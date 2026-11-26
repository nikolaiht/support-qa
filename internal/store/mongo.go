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

// OpenMongo connects, verifies the connection and ensures the index.
func OpenMongo(ctx context.Context, uri, database string) (*MongoStore, error) {
	// Five seconds is the default; a serverSelectionTimeoutMS in the URI wins.
	client, err := mongo.Connect(options.Client().SetServerSelectionTimeout(5 * time.Second).ApplyURI(uri))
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

// judgeKeys are the stored fields of evaluation.Judge, in index order.
var judgeKeys = []string{"rubric_id", "prompt_id", "judge_model", "judge_settings"}

// ensureIndexes creates the one index the code queries by: every read
// selects a judge and sorts by conversation time, then id. Lookups by key
// use the built-in _id index.
func (s *MongoStore) ensureIndexes(ctx context.Context) error {
	keys := bson.D{}
	for _, k := range judgeKeys {
		keys = append(keys, bson.E{Key: k, Value: 1})
	}
	keys = append(keys, bson.E{Key: "conversation_at", Value: 1}, bson.E{Key: "_id", Value: 1})
	if _, err := s.coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys}); err != nil {
		return fmt.Errorf("create index: %w", err)
	}
	return nil
}

// Save implements Store. An unscored evaluation is written with a filter
// that does not match a stored scored one. The upsert then tries to insert a
// second document with the same _id, and MongoDB answers with a duplicate
// key error: the scored evaluation was kept.
func (s *MongoStore) Save(ctx context.Context, ev evaluation.Evaluation) (bool, error) {
	filter := bson.D{{Key: "_id", Value: ev.ID}}
	unscored := ev.Outcome != evaluation.OutcomeScored
	if unscored {
		filter = append(filter, bson.E{Key: "outcome", Value: bson.D{{Key: "$ne", Value: evaluation.OutcomeScored}}})
	}
	_, err := s.coll.ReplaceOne(ctx, filter, ev, options.Replace().SetUpsert(true))
	if unscored && mongo.IsDuplicateKeyError(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("save evaluation %s: %w", ev.ID, err)
	}
	return true, nil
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
	cur, err := s.coll.Find(ctx, f.bson(), options.Find().SetSort(bson.D{{Key: "conversation_at", Value: 1}, {Key: "_id", Value: 1}}))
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

// Judges implements Store.
func (s *MongoStore) Judges(ctx context.Context, f Filter) ([]JudgeCount, error) {
	id := bson.D{}
	for _, k := range judgeKeys {
		id = append(id, bson.E{Key: k, Value: "$" + k})
	}
	cur, err := s.coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: f.bson()}},
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: id},
			{Key: "evaluations", Value: bson.D{{Key: "$sum", Value: 1}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("list judges: %w", err)
	}
	var groups []struct {
		Judge       evaluation.Judge `bson:"_id"`
		Evaluations int              `bson:"evaluations"`
	}
	if err := cur.All(ctx, &groups); err != nil {
		return nil, fmt.Errorf("decode judges: %w", err)
	}
	var out []JudgeCount
	for _, g := range groups {
		out = append(out, JudgeCount{Judge: g.Judge, Evaluations: g.Evaluations})
	}
	sortJudges(out)
	return out, nil
}

// Close implements Store.
func (s *MongoStore) Close(ctx context.Context) error {
	return s.client.Disconnect(ctx)
}

// bson renders the filter as a query: one equality per non-empty field.
func (f Filter) bson() bson.D {
	query := bson.D{}
	for i, v := range []string{f.Judge.RubricID, f.Judge.PromptID, f.Judge.Model, f.Judge.Settings} {
		if v != "" {
			query = append(query, bson.E{Key: judgeKeys[i], Value: v})
		}
	}
	return query
}

// normalizeTimes gives every store the precision of a BSON date
// (milliseconds, UTC), so both implementations return the same values.
func normalizeTimes(ev evaluation.Evaluation) evaluation.Evaluation {
	ev.ConversationAt = ev.ConversationAt.Truncate(time.Millisecond).UTC()
	ev.EvaluatedAt = ev.EvaluatedAt.Truncate(time.Millisecond).UTC()
	return ev
}
