package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func TestPromiseListLimit(t *testing.T) {
	t.Log(promiseListLimit)
	requests := make(chan int, 3)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var query struct {
			Limit             int
			ExclusiveStartKey map[string]map[string]string
		}
		if err := json.NewDecoder(request.Body).Decode(&query); err != nil {
			t.Errorf("decode query: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- query.Limit:
		default:
			t.Error("too many query requests")
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "application/x-amz-json-1.0")
		switch query.ExclusiveStartKey["sk"]["S"] {
		case "":
			fmt.Fprint(writer, `{"Items":[{"sk":{"S":"d"},"version":{"S":"1"},"data":{"S":"{}"}}],"LastEvaluatedKey":{"pk":{"S":"audit"},"sk":{"S":"d"}}}`)
		case "d":
			fmt.Fprint(writer, `{"Items":[{"sk":{"S":"c"},"version":{"S":"1"},"data":{"S":"{}"}},{"sk":{"S":"b"},"version":{"S":"1"},"data":{"S":"{}"}}],"LastEvaluatedKey":{"pk":{"S":"audit"},"sk":{"S":"b"}}}`)
		default:
			t.Error("queried past the list limit")
			writer.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client := dynamodb.New(dynamodb.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(server.URL), HTTPClient: server.Client(),
		Credentials: aws.AnonymousCredentials{},
	})
	memory := newMemory()
	for _, sortKey := range []string{"a", "b", "c", "d"} {
		id := key{"audit", sortKey}
		memory.rows[id] = row{key: id, version: "1", data: []byte("{}")}
	}
	for name, db := range map[string]store{"DynamoDB": &dynamo{client: client, table: "test"}, "in-memory": memory} {
		t.Run(name, func(t *testing.T) {
			items, err := db.list(t.Context(), "audit", "", "", 3)
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, item := range items {
				keys = append(keys, item.sk)
			}
			if !slices.Equal(keys, []string{"d", "c", "b"}) {
				t.Errorf("list returned %v, want [d c b]", keys)
			}
		})
	}
	close(requests)
	var limits []int
	for limit := range requests {
		limits = append(limits, limit)
	}
	if !slices.Equal(limits, []int{3, 2}) {
		t.Errorf("query limits = %v, want [3 2]", limits)
	}
}
