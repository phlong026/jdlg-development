package component

import (
	"context"
	"errors"
	"strings"

	"github.com/alibabacloud-go/darabonba-openapi/v2/client"
	dytnsapi "github.com/alibabacloud-go/dytnsapi-20200217/v4/client"
	"github.com/alibabacloud-go/tea/dara"
	"github.com/alibabacloud-go/tea/tea"

	"service/config"
)

// Authentication material and SDK errors may contain identity data. None of
// them may escape through a response, a log or an application remark.
var errVerificationUnavailable = errors.New("实名认证服务暂不可用")

func verifierClient(cfg config.AliyunSMSConfig, authCode string) (*dytnsapi.Client, error) {
	if strings.TrimSpace(authCode) == "" || strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.AccessKeySecret) == "" {
		return nil, errVerificationUnavailable
	}
	c, err := dytnsapi.NewClient(&client.Config{
		AccessKeyId: tea.String(cfg.AccessKeyID), AccessKeySecret: tea.String(cfg.AccessKeySecret),
		Endpoint: tea.String("dytnsapi.aliyuncs.com"),
	})
	if err != nil {
		return nil, errVerificationUnavailable
	}
	return c, nil
}

func verificationOptions() *dara.RuntimeOptions {
	return &dara.RuntimeOptions{ConnectTimeout: tea.Int(3000), ReadTimeout: tea.Int(7000), Autoretry: tea.Bool(false)}
}

// VerifyIDCardTwo accepts only an explicit match from the identity service.
func VerifyIDCardTwo(ctx context.Context, cfg config.AliyunSMSConfig, realName, idCardNo string) (bool, string, error) {
	realName, idCardNo = strings.TrimSpace(realName), strings.TrimSpace(idCardNo)
	if realName == "" || idCardNo == "" {
		return false, "姓名或身份证号不能为空", nil
	}
	c, err := verifierClient(cfg, cfg.PersonalAuthCode)
	if err != nil {
		return false, "", err
	}
	req := &dytnsapi.CertNoTwoElementVerificationRequest{
		AuthCode: tea.String(cfg.PersonalAuthCode), CertName: tea.String(realName), CertNo: tea.String(idCardNo),
	}
	resp, err := c.CertNoTwoElementVerificationWithContext(ctx, req, verificationOptions())
	if err != nil || ctx.Err() != nil {
		return false, "", errVerificationUnavailable
	}
	return personalVerificationResult(resp)
}

func personalVerificationResult(resp *dytnsapi.CertNoTwoElementVerificationResponse) (bool, string, error) {
	if resp == nil || resp.Body == nil || tea.StringValue(resp.Body.Code) != "OK" || resp.Body.Data == nil {
		return false, "", errVerificationUnavailable
	}
	switch tea.StringValue(resp.Body.Data.IsConsistent) {
	case "1":
		return true, "", nil
	case "0":
		return false, "姓名与身份证号不一致", nil
	case "2":
		return false, "查无此人", nil
	default:
		return false, "", errVerificationUnavailable
	}
}

// VerifyEnterpriseThree requires an active enterprise and a matching identity.
func VerifyEnterpriseThree(ctx context.Context, cfg config.AliyunSMSConfig, companyName, creditCode, legalPerson string) (bool, string, error) {
	companyName, creditCode, legalPerson = strings.TrimSpace(companyName), strings.TrimSpace(creditCode), strings.TrimSpace(legalPerson)
	if companyName == "" || creditCode == "" || legalPerson == "" {
		return false, "企业名称、统一社会信用代码或法人姓名不能为空", nil
	}
	c, err := verifierClient(cfg, cfg.EnterpriseAuthCode)
	if err != nil {
		return false, "", err
	}
	req := &dytnsapi.CompanyThreeElementsVerificationRequest{
		AuthCode: tea.String(cfg.EnterpriseAuthCode), EpCertName: tea.String(companyName), EpCertNo: tea.String(creditCode), LegalPersonCertName: tea.String(legalPerson),
	}
	resp, err := c.CompanyThreeElementsVerificationWithContext(ctx, req, verificationOptions())
	if err != nil || ctx.Err() != nil {
		return false, "", errVerificationUnavailable
	}
	return enterpriseVerificationResult(resp)
}

func enterpriseVerificationResult(resp *dytnsapi.CompanyThreeElementsVerificationResponse) (bool, string, error) {
	if resp == nil || resp.Body == nil || tea.StringValue(resp.Body.Code) != "OK" || resp.Body.Data == nil || resp.Body.Data.ReasonCode == nil {
		return false, "", errVerificationUnavailable
	}
	data := resp.Body.Data
	switch *data.ReasonCode {
	case 0:
		if tea.StringValue(data.VerifyResult) == "true" && len(data.InconsistentData) == 0 {
			return true, "", nil
		}
		return false, "", errVerificationUnavailable
	case 1:
		return false, "企业非正常营业", nil
	case 2:
		return false, "企业信息与法人不一致", nil
	case 3:
		return false, "企业名称或证件号有误", nil
	case 4:
		return false, "查无该企业", nil
	case 5:
		return false, "法人信息在库中不存在", nil
	default:
		return false, "", errVerificationUnavailable
	}
}
