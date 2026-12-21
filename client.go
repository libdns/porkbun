package porkbun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/libdns/libdns"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
)

const ApiBase = "https://api.porkbun.com/api/json/v3"

// LibdnsZoneToPorkbunDomain Strips the trailing dot from a Zone
func LibdnsZoneToPorkbunDomain(zone string) string {
	return strings.TrimSuffix(zone, ".")
}

// Converts libdns' name representation to porkbun's
func LibdnsNameToPorkbunName(name string, zone string) string {
	relativeName := libdns.RelativeName(name, zone)
	if relativeName == "@" {
		return ""
	} else {
		return relativeName
	}
}

// CheckCredentials allows verifying credentials work in test scripts
func (p *Provider) CheckCredentials(_ context.Context) (string, error) {
	credentialJson, err := json.Marshal(p.getCredentials())
	if err != nil {
		return "", err
	}

	response, err := MakeApiRequest("/ping", bytes.NewReader(credentialJson), pkbnPingResponse{})

	if err != nil {
		return "", err
	}

	if response.Status != "SUCCESS" {
		return "", err
	}

	return response.YourIP, nil
}

func (p *Provider) getCredentials() ApiCredentials {
	return ApiCredentials{p.APIKey, p.APISecretKey}
}

func (p *Provider) setRRset(zone string, records []libdns.Record) ([]libdns.Record, error) {
	credentials := p.getCredentials()
	trimmedZone := LibdnsZoneToPorkbunDomain(zone)
	rr := records[0].RR()

	credentialJson, err := json.Marshal(credentials)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("/dns/retrieveByNameType/%s/%s/%s", trimmedZone, rr.Type, LibdnsNameToPorkbunName(rr.Name, zone))
	response, err := MakeApiRequest(endpoint, bytes.NewReader(credentialJson), pkbnRecordsResponse{})
	if err != nil {
		return nil, err
	}
	if response.Status != "SUCCESS" {
		return nil, fmt.Errorf("invalid response status %s", response.Status)
	}
	existing := response.Records

	var set, changed []libdns.Record
	var payloads []pkbnRecordPayload
	seen := map[[2]string]bool{}
	for _, record := range records {
		payload, err := porkbunRecordPayload(record, &credentials, zone)
		if err != nil {
			return nil, err
		}
		if seen[[2]string{payload.Content, payload.TTL}] {
			set = append(set, record)
			continue
		}
		seen[[2]string{payload.Content, payload.TTL}] = true
		i := indexOfRecord(existing, payload, true)
		if i < 0 {
			changed = append(changed, record)
			payloads = append(payloads, payload)
			continue
		}
		existing = append(existing[:i], existing[i+1:]...)
		set = append(set, record)
	}

	for i, payload := range payloads {
		endpoint := "/dns/create/" + trimmedZone
		if len(existing) > 0 {
			j := indexOfRecord(existing, payload, false)
			if j < 0 {
				j = 0
			}
			endpoint = fmt.Sprintf("/dns/edit/%s/%s", trimmedZone, existing[j].ID)
			existing = append(existing[:j], existing[j+1:]...)
		}
		reqJson, err := json.Marshal(payload)
		if err != nil {
			return set, err
		}
		response, err := MakeApiRequest(endpoint, bytes.NewReader(reqJson), pkbnResponseStatus{})
		if err != nil {
			return set, err
		}
		if response.Status != "SUCCESS" {
			return set, response
		}
		set = append(set, changed[i])
	}

	for _, record := range existing {
		response, err := MakeApiRequest(fmt.Sprintf("/dns/delete/%s/%s", trimmedZone, record.ID), bytes.NewReader(credentialJson), pkbnResponseStatus{})
		if err != nil {
			return set, err
		}
		if response.Status != "SUCCESS" {
			return set, response
		}
	}

	return set, nil
}

func indexOfRecord(records []pkbnRecord, payload pkbnRecordPayload, matchTTL bool) int {
	for i, record := range records {
		if record.Content == payload.Content && (!matchTTL || record.TTL == payload.TTL) {
			return i
		}
	}
	return -1
}

func (p *Provider) getZones(_ context.Context) ([]libdns.Zone, error) {
	credentials := p.getCredentials()

	reqJson, err := json.Marshal(credentials)
	if err != nil {
		return nil, err
	}

	response, err := MakeApiRequest("/domain/listAll", bytes.NewReader(reqJson), pkbnDomainResponse{})
	if err != nil {
		return nil, err
	}

	if response.Status != "SUCCESS" {
		return nil, fmt.Errorf("Invalid response status %s", response.Status)
	}

	var zones []libdns.Zone

	for _, zone := range response.Domains {
		asZone := libdns.Zone{
			Name: zone.Domain,
		}
		zones = append(zones, asZone)
	}

	return zones, nil
}

func MakeApiRequest[T any](endpoint string, body io.Reader, responseType T) (T, error) {
	client := http.Client{}

	fullUrl := ApiBase + endpoint
	u, err := url.Parse(fullUrl)
	if err != nil {
		return responseType, err
	}

	req, err := http.NewRequest("POST", u.String(), body)
	if err != nil {
		return responseType, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return responseType, err
	}
	defer func(Body io.ReadCloser) {
		err := Body.Close()
		if err != nil {
			log.Fatal("Couldn't close body")
		}
	}(resp.Body)

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		err = errors.New("Invalid http response status, " + string(bodyBytes) + " for endpoint " + endpoint)
		return responseType, err
	}

	result, err := io.ReadAll(resp.Body)
	if err != nil {
		return responseType, err
	}

	err = json.Unmarshal(result, &responseType)

	if err != nil {
		return responseType, err
	}

	return responseType, nil
}
