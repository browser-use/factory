package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type dynamo struct {
	client *dynamodb.Client
	table  string
}

func attribute(value string) types.AttributeValue { return &types.AttributeValueMemberS{Value: value} }

func dynamoKey(id key) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"pk": attribute(id.pk), "sk": attribute(id.sk)}
}

func decodeRow(id key, item map[string]types.AttributeValue) (row, error) {
	result := row{key: id}
	if len(item) == 0 {
		return result, nil
	}
	version, versionOK := item["version"].(*types.AttributeValueMemberS)
	data, dataOK := item["data"].(*types.AttributeValueMemberS)
	if !versionOK || !dataOK || version.Value == "" {
		return result, errors.New("invalid DynamoDB row")
	}
	result.version, result.data = version.Value, []byte(data.Value)
	return result, nil
}

func (db *dynamo) get(ctx context.Context, id key) (row, error) {
	output, err := db.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &db.table, Key: dynamoKey(id), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return row{}, err
	}
	return decodeRow(id, output.Item)
}

func (db *dynamo) list(ctx context.Context, partition, prefix, before string, limit int) ([]row, error) {
	input := &dynamodb.QueryInput{
		TableName: &db.table, ConsistentRead: aws.Bool(true), ScanIndexForward: aws.Bool(false),
		KeyConditionExpression:    aws.String("#pk = :pk"),
		ExpressionAttributeNames:  map[string]string{"#pk": "pk"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": attribute(partition)},
	}
	if prefix != "" {
		input.KeyConditionExpression = aws.String("#pk = :pk AND begins_with(#sk, :prefix)")
		input.ExpressionAttributeNames["#sk"] = "sk"
		input.ExpressionAttributeValues[":prefix"] = attribute(prefix)
	}
	if before != "" {
		input.ExclusiveStartKey = dynamoKey(key{partition, before})
	}
	var items []row
	for {
		if limit > 0 {
			input.Limit = aws.Int32(int32(min(limit-len(items), math.MaxInt32)))
		}
		page, err := db.client.Query(ctx, input)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			sortKey, ok := item["sk"].(*types.AttributeValueMemberS)
			if !ok {
				return nil, errors.New("missing DynamoDB sort key")
			}
			decoded, err := decodeRow(key{partition, sortKey.Value}, item)
			if err != nil {
				return nil, err
			}
			items = append(items, decoded)
			if limit > 0 && len(items) == limit {
				return items, nil
			}
		}
		if len(page.LastEvaluatedKey) == 0 {
			return items, nil
		}
		input.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

func (db *dynamo) apply(ctx context.Context, changes ...change) error {
	items := make([]types.TransactWriteItem, 0, len(changes))
	for _, update := range changes {
		id := dynamoKey(update.key)
		var condition *string
		var names map[string]string
		var values map[string]types.AttributeValue
		if update.expect != nil {
			condition = aws.String("attribute_not_exists(#pk)")
			names = map[string]string{"#pk": "pk"}
			if *update.expect != "" {
				condition = aws.String("#version = :version")
				names = map[string]string{"#version": "version"}
				values = map[string]types.AttributeValue{":version": attribute(*update.expect)}
			}
		}
		switch {
		case update.put != nil:
			id["version"], id["data"] = attribute(update.put.version), attribute(string(update.put.data))
			if update.put.expires != 0 {
				id["expires"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(update.put.expires, 10)}
			}
			items = append(items, types.TransactWriteItem{Put: &types.Put{
				TableName: &db.table, Item: id, ConditionExpression: condition, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		case update.remove:
			items = append(items, types.TransactWriteItem{Delete: &types.Delete{
				TableName: &db.table, Key: id, ConditionExpression: condition, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		default:
			items = append(items, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
				TableName: &db.table, Key: id, ConditionExpression: condition, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		}
	}
	_, err := db.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	var canceled *types.TransactionCanceledException
	if errors.As(err, &canceled) {
		for _, reason := range canceled.CancellationReasons {
			if code := aws.ToString(reason.Code); code == "ConditionalCheckFailed" || code == "TransactionConflict" {
				return fmt.Errorf("%w: %s", errConflict, code)
			}
		}
	}
	return err
}
