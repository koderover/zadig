package mongodb

import (
	"context"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	pkgconfig "github.com/koderover/zadig/v2/pkg/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
)

type TerminalCommandColl struct {
	*mongo.Collection

	coll string
}

func NewTerminalCommandColl() *TerminalCommandColl {
	name := models.TerminalCommand{}.TableName()
	return &TerminalCommandColl{
		Collection: mongotool.Database(config.MongoDatabase()).Collection(name),
		coll:       name,
	}
}

func (c *TerminalCommandColl) GetCollectionName() string { return c.coll }

func (c *TerminalCommandColl) EnsureIndex(ctx context.Context) error {
	indexes := []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "session_id", Value: 1}, {Key: "seq", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "created_at", Value: -1}, {Key: "seq", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.D{{Key: "session_id", Value: 1}, {Key: "created_at", Value: -1}, {Key: "seq", Value: -1}, {Key: "_id", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.D{{Key: "project_name", Value: 1}, {Key: "created_at", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.D{{Key: "username", Value: 1}, {Key: "created_at", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.D{{Key: "target_name", Value: 1}, {Key: "created_at", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.D{{Key: "remote_addr", Value: 1}, {Key: "created_at", Value: -1}},
			Options: options.Index().SetUnique(false),
		},
	}
	// Commands are exact-match filters and may be too long for a regular index key.
	// Amazon DocumentDB does not support hashed indexes, so skip it there.
	if !pkgconfig.IsDocumentDB() {
		indexes = append(indexes, mongo.IndexModel{
			Keys:    bson.D{{Key: "command", Value: "hashed"}},
			Options: options.Index().SetUnique(false),
		})
	}
	_, err := c.Indexes().CreateMany(ctx, indexes, mongotool.CreateIndexOptions(ctx))
	return err
}

func (c *TerminalCommandColl) CreateMany(commands []*models.TerminalCommand) error {
	docs := make([]interface{}, 0, len(commands))
	for _, command := range commands {
		docs = append(docs, command)
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalAuditMongoTimeout)
	defer cancel()
	_, err := c.InsertMany(ctx, docs)
	return err
}

func (c *TerminalCommandColl) List(args *models.TerminalCommandListArgs, sortAsc bool) ([]*models.TerminalCommand, int64, error) {
	resp := make([]*models.TerminalCommand, 0)
	ctx, cancel := context.WithTimeout(context.Background(), terminalAuditMongoTimeout)
	defer cancel()
	query := bson.M{}
	if args.SessionID != "" {
		query["session_id"] = args.SessionID
	}
	if args.ProjectName != "" {
		query["project_name"] = args.ProjectName
	}
	if args.Username != "" {
		query["username"] = args.Username
	}
	if args.TargetName != "" {
		query["target_name"] = args.TargetName
	}
	if args.RemoteAddr != "" {
		query["remote_addr"] = args.RemoteAddr
	}
	if args.Command != "" {
		query["command"] = args.Command
	}
	if args.StartTime > 0 || args.EndTime > 0 {
		timeQuery := bson.M{}
		if args.StartTime > 0 {
			timeQuery["$gte"] = args.StartTime
		}
		if args.EndTime > 0 {
			timeQuery["$lte"] = args.EndTime
		}
		query["created_at"] = timeQuery
	}

	sortDirection := -1
	if sortAsc {
		sortDirection = 1
	}
	opts := options.Find().SetSort(bson.D{
		{Key: "created_at", Value: sortDirection},
		{Key: "seq", Value: sortDirection},
		{Key: "_id", Value: sortDirection},
	})
	opts.SetSkip((args.PageNum - 1) * args.PageSize).SetLimit(args.PageSize)
	cursor, err := c.Find(ctx, query, opts)
	if err != nil {
		return nil, 0, err
	}
	defer cursor.Close(ctx)

	if err := cursor.All(ctx, &resp); err != nil {
		return nil, 0, err
	}
	total, err := c.CountDocuments(ctx, query)
	return resp, total, err
}
