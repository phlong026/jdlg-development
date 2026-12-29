package component

import (
	"context"
	"testing"

	dytnsapi "github.com/alibabacloud-go/dytnsapi-20200217/v4/client"
	"github.com/alibabacloud-go/tea/tea"
	"service/config"
)

func TestCertificationProviderResponses(t *testing.T) {
	for _, tc := range []struct {
		code       string
		consistent *string
		passed     bool
	}{
		{"OK", tea.String("1"), true}, {"OK", tea.String("0"), false}, {"OK", tea.String("2"), false}, {"OK", nil, false},
		{"OK", tea.String(""), false}, {"ERROR", tea.String("1"), false},
	} {
		result := &dytnsapi.CertNoTwoElementVerificationResponse{Body: &dytnsapi.CertNoTwoElementVerificationResponseBody{
			Code: tea.String(tc.code), Data: &dytnsapi.CertNoTwoElementVerificationResponseBodyData{IsConsistent: tc.consistent},
		}}
		if passed, _, _ := personalVerificationResult(result); passed != tc.passed {
			t.Errorf("personal provider result passed=%v", passed)
		}
	}
	for _, tc := range []struct {
		result string
		reason *int64
		passed bool
	}{
		{"true", tea.Int64(0), true}, {"true", nil, false}, {"true", tea.Int64(1), false}, {"true", tea.Int64(2), false},
		{"true", tea.Int64(3), false}, {"true", tea.Int64(4), false}, {"true", tea.Int64(5), false},
		{"false", tea.Int64(0), false}, {"", tea.Int64(0), false}, {"true", tea.Int64(42), false},
	} {
		result := &dytnsapi.CompanyThreeElementsVerificationResponse{Body: &dytnsapi.CompanyThreeElementsVerificationResponseBody{
			Code: tea.String("OK"), Data: &dytnsapi.CompanyThreeElementsVerificationResponseBodyData{
				VerifyResult: tea.String(tc.result), ReasonCode: tc.reason,
			},
		}}
		if passed, _, _ := enterpriseVerificationResult(result); passed != tc.passed {
			t.Errorf("enterprise result=%q reason=%v passed=%v", tc.result, tc.reason, passed)
		}
		result.Body.Data.InconsistentData = []*string{tea.String("CertName")}
		if passed, _, _ := enterpriseVerificationResult(result); passed {
			t.Error("contradiction accepted")
		}
		result.Body.Data.InconsistentData = nil
		result.Body.Code = tea.String("ERROR")
		if passed, _, _ := enterpriseVerificationResult(result); passed {
			t.Error("error accepted")
		}
	}
	if yes, _, err := enterpriseVerificationResult(nil); yes || err == nil {
		t.Error("nil enterprise response accepted")
	}
	if yes, _, err := personalVerificationResult(nil); yes || err == nil {
		t.Error("nil personal response accepted")
	}
}

func TestCertificationVerifierUnavailable(t *testing.T) {
	for _, cfg := range []config.AliyunSMSConfig{
		{},
		{AccessKeyID: "test", AccessKeySecret: "test", PersonalAuthCode: " ", EnterpriseAuthCode: " "},
		{AccessKeyID: "test", PersonalAuthCode: "test", EnterpriseAuthCode: "test"},
		{AccessKeySecret: "test", PersonalAuthCode: "test", EnterpriseAuthCode: "test"},
	} {
		if passed, _, err := VerifyIDCardTwo(context.Background(), cfg, "name", "test"); passed || err == nil {
			t.Error("incomplete configuration accepted")
		}
		if passed, _, err := VerifyEnterpriseThree(context.Background(), cfg, "name", "test", "representative"); passed || err == nil {
			t.Error("incomplete configuration accepted")
		}
	}
	opts := verificationOptions()
	if opts.ConnectTimeout == nil || *opts.ConnectTimeout != 3000 || opts.ReadTimeout == nil || *opts.ReadTimeout != 7000 || opts.Autoretry == nil || *opts.Autoretry {
		t.Error("identity verification must be bounded and single-attempt")
	}
}
