package coverletters

import (
	"bytes"
	"context"
	"log"
	"strings"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/yuin/goldmark"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type outgoingEmailEnvelope struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
}

func buildCoverLetterHTML(markdown, signature string) (string, error) {
	var rendered bytes.Buffer
	if err := goldmark.Convert([]byte(markdown), &rendered); err != nil {
		return "", err
	}
	html := rendered.String()
	if strings.TrimSpace(signature) != "" {
		html += "<br><br>\n" + signature
	}
	return html, nil
}

func idCandidates(value interface{}) []interface{} {
	switch v := value.(type) {
	case primitive.ObjectID:
		return []interface{}{v}
	case string:
		if v == "" {
			return nil
		}
		if oid, err := primitive.ObjectIDFromHex(v); err == nil {
			return []interface{}{oid, v}
		}
		return []interface{}{v}
	default:
		return nil
	}
}

func stringValue(value interface{}) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func findDocumentByID(ctx context.Context, collection MongoCollectionIface, rawID interface{}) (bson.M, bool) {
	for _, candidate := range idCandidates(rawID) {
		var doc bson.M
		if err := collection.FindOne(ctx, bson.M{"_id": candidate}).Decode(&doc); err == nil {
			return doc, true
		} else if err != mongo.ErrNoDocuments {
			log.Printf("cover letter email lookup failed: %v", err)
		}
	}
	return nil, false
}

func findDocumentByField(ctx context.Context, collection MongoCollectionIface, field string, rawValue interface{}) (bson.M, bool) {
	for _, candidate := range idCandidates(rawValue) {
		var doc bson.M
		if err := collection.FindOne(ctx, bson.M{field: candidate}).Decode(&doc); err == nil {
			return doc, true
		} else if err != mongo.ErrNoDocuments {
			log.Printf("cover letter email lookup by %s failed: %v", field, err)
		}
	}
	return nil, false
}

// resolveCoverLetterSenderContext resolves the identity signature and company
// name using the same recipient -> company -> field -> identity path as the
// cover-letter generator. Missing links are non-fatal: the email is sent
// unsigned with a generic subject.
func resolveCoverLetterSenderContext(ctx context.Context, client MongoClientIface, userID string, recipient bson.M) (signature string, companyName string) {
	companyID := recipient["company_id"]
	if companyID == nil {
		return "", ""
	}
	companies := client.Database(db.GetDatabaseName("companies", "")).Collection("companies")
	company, ok := findDocumentByID(ctx, companies, companyID)
	if !ok {
		return "", ""
	}
	companyName = stringValue(company["name"])

	fieldID := company["field_id"]
	if fieldID == nil {
		return "", companyName
	}
	identities := client.Database(db.GetDatabaseName("identities", userID)).Collection("identities")
	identity, ok := findDocumentByField(ctx, identities, "field_id", fieldID)
	if !ok {
		return "", companyName
	}
	return stringValue(identity["html_signature"]), companyName
}

func coverLetterSubject(companyName string) string {
	if strings.TrimSpace(companyName) == "" {
		return "Cover Letter"
	}
	return "Cover Letter – " + companyName
}
