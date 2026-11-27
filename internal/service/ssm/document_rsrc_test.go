package ssm

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/stretchr/testify/require"
)

func TestDocumentPreparation(t *testing.T) {
	r := DocumentResource{Name: "doc", Content: "not json\n", DocumentType: "Command"}
	in, ids := r.prepareRequest()
	require.Equal(t, &ssm.CreateDocumentInput{Name: aws.String("doc"),
		Content: aws.String("not json\n"), DocumentType: types.DocumentTypeCommand,
		DocumentFormat: types.DocumentFormatJson}, in)
	require.Empty(t, ids)
}

func TestDocumentPreparationPopulatedAndEmpty(t *testing.T) {
	attachments := []DocumentAttachment{
		{Key: "S3FileUrl", Name: aws.String("first.py"), Values: []string{"s3://b/first"}},
		{Key: "AttachmentReference", Name: aws.String(""), Values: []string{"other/3/file", "next"}},
	}
	r := DocumentResource{Name: "doc", Content: "raw\n", DocumentType: "Automation",
		DocumentFormat: aws.String("TEXT"), TargetType: aws.String("/AWS::EC2::Instance"),
		VersionName: aws.String("ver"), AttachmentsSource: &attachments,
		Permissions: &map[string]string{"type": "Share", "account_ids": "a,b,a,, c,"},
		Tags:        &map[string]string{"z": "2", "a": "1"}}
	in, ids := r.prepareRequest()
	require.Equal(t, &ssm.CreateDocumentInput{Name: aws.String("doc"), Content: aws.String("raw\n"),
		DocumentType: types.DocumentTypeAutomation, DocumentFormat: types.DocumentFormatText,
		TargetType: r.TargetType, VersionName: r.VersionName,
		Attachments: []types.AttachmentsSource{
			{Key: types.AttachmentsSourceKeyS3FileUrl, Name: aws.String("first.py"),
				Values: []string{"s3://b/first"}},
			{Key: types.AttachmentsSourceKeyAttachmentReference, Values: []string{"other/3/file", "next"}},
		}, Tags: []types.Tag{{Key: aws.String("a"), Value: aws.String("1")},
			{Key: aws.String("z"), Value: aws.String("2")}}}, in)
	require.Equal(t, []string{"a", "b", "a", "", " c", ""}, ids)
	r.AttachmentsSource = &[]DocumentAttachment{}
	r.Permissions = &map[string]string{"type": "Share", "account_ids": ""}
	r.TargetType, r.VersionName = aws.String(""), aws.String("")
	in, ids = r.prepareRequest()
	require.Nil(t, in.Attachments)
	require.Nil(t, in.TargetType)
	require.Nil(t, in.VersionName)
	require.Empty(t, ids)
}

func TestDocumentMissingIdentity(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"document does not exist", true}, {"does not exist", true},
		{"Document Does Not Exist", false}, {"invalid document", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			require.Equal(t, tc.want, documentMissing(&types.InvalidDocument{
				Message: aws.String(tc.message)}))
		})
	}
	require.False(t, documentMissing(nil))
	require.False(t, documentMissing(&types.InvalidDocumentContent{
		Message: aws.String("does not exist")}))
}

func TestDocumentAccountMembershipDifference(t *testing.T) {
	require.Equal(t, []string{"a", "", "", "a", ""}, documentDifference(
		[]string{"a", "", "", "a", "x", ""}, []string{"x"}))
	require.Empty(t, documentDifference([]string{"a", "", "a"}, []string{"", "a"}))
}
