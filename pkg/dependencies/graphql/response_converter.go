package graphql

import (
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

type (
	featureResponsePayload            = SetEndpointFeaturesSetEndpointFeaturesSetEndpointFeaturesResponseFeatureControlResponsesFeatureControlResponseResponsePayloadFeatureResponsePayload
	answerGeneratedForSessionResponse = SetEndpointFeaturesSetEndpointFeaturesSetEndpointFeaturesResponseFeatureControlResponsesFeatureControlResponseResponsePayloadAnswerGeneratedForSessionResponse
)

// ConvertToFeatureControlResponse converts a GraphQL SetEndpointFeaturesResponse to alexaapimodels format.
func ConvertToFeatureControlResponse(gqlResp *SetEndpointFeaturesResponse) *alexaapimodels.FeatureControlResponse {
	if gqlResp == nil {
		return nil
	}

	response := &alexaapimodels.FeatureControlResponse{
		FeatureControlResponses: make([]alexaapimodels.FeatureControlResponseItem, 0),
		Errors:                  make([]alexaapimodels.FeatureControlError, 0),
	}

	// Convert feature control responses
	setEndpointFeatures := gqlResp.GetSetEndpointFeatures()
	for _, resp := range setEndpointFeatures.GetFeatureControlResponses() {
		item := alexaapimodels.FeatureControlResponseItem{
			EndpointID:           resp.GetEndpointId(),
			FeatureName:          string(resp.GetFeatureName()),
			Instance:             resp.GetInstance(),
			FeatureOperationName: string(resp.GetFeatureOperationName()),
			Payload:              resp.GetPayload(),
			Code:                 resp.GetCode(),
			ResponsePayload:      convertResponsePayload(resp.GetResponsePayload()),
		}
		response.FeatureControlResponses = append(response.FeatureControlResponses, item)
	}

	// Convert errors
	for _, err := range setEndpointFeatures.GetErrors() {
		errorItem := alexaapimodels.FeatureControlError{
			EndpointID:           err.GetEndpointId(),
			FeatureName:          string(err.GetFeatureName()),
			Instance:             err.GetInstance(),
			FeatureOperationName: string(err.GetFeatureOperationName()),
			Payload:              err.GetPayload(),
			Code:                 err.GetCode(),
			Message:              err.GetMessage(),
		}
		response.Errors = append(response.Errors, errorItem)
	}

	return response
}

// convertLockResponse converts a SetLockFeature answer. A lock has no response payload.
func convertLockResponse(gqlResp *SetLockFeatureResponse) *alexaapimodels.FeatureControlResponse {
	setEndpointFeatures := gqlResp.GetSetEndpointFeatures()
	response := &alexaapimodels.FeatureControlResponse{
		FeatureControlResponses: make([]alexaapimodels.FeatureControlResponseItem, 0),
		Errors:                  make([]alexaapimodels.FeatureControlError, 0),
	}

	for _, resp := range setEndpointFeatures.GetFeatureControlResponses() {
		response.FeatureControlResponses = append(response.FeatureControlResponses, alexaapimodels.FeatureControlResponseItem{
			EndpointID:           resp.GetEndpointId(),
			FeatureName:          string(resp.GetFeatureName()),
			Instance:             resp.GetInstance(),
			FeatureOperationName: string(resp.GetFeatureOperationName()),
			Payload:              resp.GetPayload(),
			Code:                 resp.GetCode(),
			ResponsePayload:      nil,
		})
	}

	for _, err := range setEndpointFeatures.GetErrors() {
		response.Errors = append(response.Errors, alexaapimodels.FeatureControlError{
			EndpointID:           err.GetEndpointId(),
			FeatureName:          string(err.GetFeatureName()),
			Instance:             err.GetInstance(),
			FeatureOperationName: string(err.GetFeatureOperationName()),
			Payload:              err.GetPayload(),
			Code:                 err.GetCode(),
			Message:              err.GetMessage(),
		})
	}

	return response
}

// convertResponsePayload gives a camera's answer a public type. Other payloads
// keep their generated type. An answer without an SDP counts as none.
func convertResponsePayload(payload featureResponsePayload) interface{} {
	switch response := payload.(type) {
	case nil:
		return nil
	case *answerGeneratedForSessionResponse:
		if response.Answer.Value == "" {
			return nil
		}

		return &alexaapimodels.RTCSessionAnswer{
			SessionID:     response.SessionId,
			SessionDomain: response.SessionDomain,
			Format:        response.Answer.Format,
			SDP:           response.Answer.Value,
		}
	default:
		return payload
	}
}

// ConvertQualityOfServiceRequest converts alexaapimodels.QualityOfServiceRequest to graphql.EndpointQualityOfServiceInput.
func ConvertQualityOfServiceRequest(req *alexaapimodels.QualityOfServiceRequest) EndpointQualityOfServiceInput {
	return EndpointQualityOfServiceInput{
		Endpoints: req.Endpoints,
		Configuration: QualityOfServiceConfiguration{
			TypeOfExperience:  QualityOfServiceExperience(req.Configuration.TypeOfExperience),
			DurationInSeconds: req.Configuration.DurationInSeconds,
		},
	}
}

// ConvertToQualityOfServiceResponse converts graphql.RequestEndpointQualityOfServiceResponse to alexaapimodels.QualityOfServiceResponse.
func ConvertToQualityOfServiceResponse(gqlResp *RequestEndpointQualityOfServiceResponse) *alexaapimodels.QualityOfServiceResponse {
	if gqlResp == nil {
		return nil
	}

	response := gqlResp.GetRequestEndpointQualityOfService()
	result := &alexaapimodels.QualityOfServiceResponse{
		DurationInSeconds: response.GetDurationInSeconds(),
		Errors:            make([]alexaapimodels.QualityOfServiceError, 0),
	}

	// Convert errors
	for _, err := range response.GetErrors() {
		errorItem := alexaapimodels.QualityOfServiceError{
			Type:    err.GetType(),
			Message: err.GetMessage(),
		}
		result.Errors = append(result.Errors, errorItem)
	}

	return result
}

// ConvertSubscribeRequest converts alexaapimodels.SubscribeRequest to graphql.SubscribeConfiguration.
func ConvertSubscribeRequest(req *alexaapimodels.SubscribeRequest) SubscribeConfiguration {
	format := SubscriptionEventFormatGraphql
	if req.Format != "" {
		format = SubscriptionEventFormat(req.Format)
	}

	reset := true
	if req.Reset != nil {
		reset = *req.Reset
	}

	version := req.Version
	if version == "" {
		version = "2"
	}

	return SubscribeConfiguration{
		// NOTE: the GraphQL format allows us to know which endpoint the event is coming from, this not possible with the default format

		Format:            format,
		Entities:          ConvertSubscribeEntities(req.Entities),
		Reset:             reset,
		Version:           version,
		DurationInMinutes: req.DurationInMinutes,
	}
}

// ConvertSubscribeEntities converts alexaapimodels.SubscribeEntity to graphql.SubscriptionFilter.
func ConvertSubscribeEntities(entities []alexaapimodels.SubscribeEntity) []SubscriptionFilter {
	filters := make([]SubscriptionFilter, 0, len(entities))
	for _, entity := range entities {
		filters = append(filters, SubscriptionFilter{
			EntityType: string(entity.EntityType),
			Ids:        append([]string(nil), entity.IDs...),
		})
	}

	return filters
}

// ConvertToSubscribeResponse converts graphql.SubscribeResponse to alexaapimodels.SubscribeResponse.
func ConvertToSubscribeResponse(gqlResp *SubscribeResponse) *alexaapimodels.SubscribeResponse {
	if gqlResp == nil {
		return nil
	}

	response := gqlResp.GetSubscribe()
	result := &alexaapimodels.SubscribeResponse{
		Entities:          response.GetEntities(),
		DurationInMinutes: response.GetDurationInMinutes(),
		Errors:            make([]alexaapimodels.SubscribeError, 0),
	}

	// Convert errors
	for _, err := range response.GetErrors() {
		errorItem := alexaapimodels.SubscribeError{
			Type:    err.GetType(),
			Message: err.GetMessage(),
		}
		result.Errors = append(result.Errors, errorItem)
	}

	return result
}
