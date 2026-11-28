// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testigd

import (
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeForwarder records what the gateway asked for, which is what the network would
// have been told to do.
type fakeForwarder struct {
	added   []Mapping
	deleted []string
	err     error
}

func (f *fakeForwarder) Add(protocol string, externalPort, internalPort int, internalClient string) error {
	if f.err != nil {
		return f.err
	}
	f.added = append(f.added, Mapping{protocol, externalPort, internalPort, internalClient})
	return nil
}

func (f *fakeForwarder) Delete(protocol string, externalPort int) error {
	f.deleted = append(f.deleted, ruleKey(protocol, externalPort))
	return nil
}

func newTestGateway(t *testing.T, forwarder Forwarder) *Gateway {
	t.Helper()
	gateway, err := New(Options{
		ExternalIP: net.ParseIP("198.51.100.1"),
		ListenAddr: "127.0.0.1:0",
		Forwarder:  forwarder,
		Logf:       t.Logf,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return gateway
}

// TestDescriptionCarriesTheDeviceChain pins the structure the client parser requires:
// an InternetGatewayDevice whose WANIPConnection service sits under WANDevice and
// WANConnectionDevice. Flattening any level makes discovery report "no compatible
// service descriptions found", with no hint about which level was wrong.
func TestDescriptionCarriesTheDeviceChain(t *testing.T) {
	doc := DescriptionXML("10.9.0.1", "5000", "uuid-1")
	for _, want := range []string{
		"<deviceType>" + deviceType + "</deviceType>",
		"<deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>",
		"<deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>",
		"<serviceType>" + serviceURN + "</serviceType>",
		"<controlURL>" + controlPath + "</controlURL>",
		"http://10.9.0.1:5000",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("description is missing %q:\n%s", want, doc)
		}
	}
	var parsed struct {
		Device struct {
			DeviceType string `xml:"deviceType"`
			Devices    []struct {
				Devices []struct {
					Services []struct {
						Type string `xml:"serviceType"`
					} `xml:"serviceList>service"`
				} `xml:"deviceList>device"`
			} `xml:"deviceList>device"`
		} `xml:"device"`
	}
	if err := xml.Unmarshal([]byte(doc), &parsed); err != nil {
		t.Fatalf("description is not well-formed: %v", err)
	}
	if len(parsed.Device.Devices) != 1 || len(parsed.Device.Devices[0].Devices) != 1 {
		t.Fatalf("expected one WANDevice holding one WANConnectionDevice, got %+v", parsed.Device)
	}
	services := parsed.Device.Devices[0].Devices[0].Services
	if len(services) != 1 || services[0].Type != serviceURN {
		t.Fatalf("expected the WANIPConnection service, got %+v", services)
	}
}

// TestSSDPReplyMatchesTheSearchedDeviceType covers the one rule the client enforces
// before it will look at a response: the ST header must equal the type it searched for.
func TestSSDPReplyMatchesTheSearchedDeviceType(t *testing.T) {
	search := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\nST: " + deviceType + "\r\n\r\n"
	reply := SSDPReply(search, "http://10.9.0.1:5000/rootDesc.xml", "uuid-1")
	for _, want := range []string{
		"HTTP/1.1 200 OK",
		"ST: " + deviceType,
		"USN: uuid:uuid-1::" + deviceType,
		"LOCATION: http://10.9.0.1:5000/rootDesc.xml",
	} {
		if !strings.Contains(reply, want) {
			t.Fatalf("reply is missing %q:\n%s", want, reply)
		}
	}
}

// TestSSDPReplyIgnoresWhatItDoesNotServe keeps the gateway from answering searches for
// devices it is not: a reply with a mismatched ST is discarded by the client anyway.
func TestSSDPReplyIgnoresWhatItDoesNotServe(t *testing.T) {
	other := "M-SEARCH * HTTP/1.1\r\nST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
	if reply := SSDPReply(other, "http://host/rootDesc.xml", "uuid-1"); reply != "" {
		t.Fatalf("answered a search for another device: %q", reply)
	}
	notASearch := "NOTIFY * HTTP/1.1\r\nST: " + deviceType + "\r\n\r\n"
	if reply := SSDPReply(notASearch, "http://host/rootDesc.xml", "uuid-1"); reply != "" {
		t.Fatalf("answered a request that is not an M-SEARCH: %q", reply)
	}
}

// TestControlReportsTheExternalAddress is the announce path: the publisher asks for the
// router's external address, and that is the address it tells consumers about.
func TestControlReportsTheExternalAddress(t *testing.T) {
	forwarder := &fakeForwarder{}
	gateway := startedGateway(t, forwarder)
	defer gateway.close()

	body := soapBody("GetExternalIPAddress", "")
	response := post(t, gateway, "GetExternalIPAddress", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	got := response.Body.String()
	if !strings.Contains(got, "<NewExternalIPAddress>198.51.100.1</NewExternalIPAddress>") {
		t.Fatalf("response does not carry the external address:\n%s", got)
	}
}

// TestAddPortMappingInstallsAForward is the point of the whole package: a mapping
// request must reach the Forwarder with the port the client listens on and the address
// the router saw it come from.
func TestAddPortMappingInstallsAForward(t *testing.T) {
	forwarder := &fakeForwarder{}
	gateway := startedGateway(t, forwarder)
	defer gateway.close()

	body := soapBody("AddPortMapping",
		"<NewRemoteHost></NewRemoteHost><NewExternalPort>7000</NewExternalPort>"+
			"<NewProtocol>TCP</NewProtocol><NewInternalPort>6881</NewInternalPort>"+
			"<NewInternalClient>10.9.0.2</NewInternalClient><NewEnabled>1</NewEnabled>"+
			"<NewPortMappingDescription>got</NewPortMappingDescription><NewLeaseDuration>0</NewLeaseDuration>")
	response := post(t, gateway, "AddPortMapping", body)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
	}
	want := Mapping{Protocol: "TCP", ExternalPort: 7000, InternalPort: 6881, InternalClient: "10.9.0.2"}
	if len(forwarder.added) != 1 || forwarder.added[0] != want {
		t.Fatalf("forwarded %+v, want %+v", forwarder.added, want)
	}
	if len(gateway.Mappings()) != 1 || gateway.Mappings()[0] != want {
		t.Fatalf("recorded %+v, want %+v", gateway.Mappings(), want)
	}

	// A forward that cannot be installed must be reported, not swallowed: a client
	// that believes it is reachable when it is not will never fall back.
	forwarder.err = io.ErrUnexpectedEOF
	response = post(t, gateway, "AddPortMapping", body)
	if response.Code == http.StatusOK {
		t.Fatalf("a failed forward was reported as success: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "<errorCode>718</errorCode>") {
		t.Fatalf("fault does not name ConflictInMappingEntry: %s", response.Body.String())
	}
}

// TestDeleteAndDescribePortMapping covers the two actions that read or remove state.
func TestDeleteAndDescribePortMapping(t *testing.T) {
	forwarder := &fakeForwarder{}
	gateway := startedGateway(t, forwarder)
	defer gateway.close()

	add := soapBody("AddPortMapping",
		"<NewExternalPort>7000</NewExternalPort><NewProtocol>TCP</NewProtocol>"+
			"<NewInternalPort>6881</NewInternalPort><NewInternalClient>10.9.0.2</NewInternalClient>")
	if response := post(t, gateway, "AddPortMapping", add); response.Code != http.StatusOK {
		t.Fatalf("AddPortMapping = %d", response.Code)
	}

	described := post(t, gateway, "GetSpecificPortMappingEntry",
		soapBody("GetSpecificPortMappingEntry", "<NewExternalPort>7000</NewExternalPort><NewProtocol>TCP</NewProtocol>"))
	if described.Code != http.StatusOK || !strings.Contains(described.Body.String(), "<NewInternalClient>10.9.0.2</NewInternalClient>") {
		t.Fatalf("GetSpecificPortMappingEntry = %d %s", described.Code, described.Body.String())
	}

	missing := post(t, gateway, "GetSpecificPortMappingEntry",
		soapBody("GetSpecificPortMappingEntry", "<NewExternalPort>9999</NewExternalPort><NewProtocol>TCP</NewProtocol>"))
	if missing.Code == http.StatusOK || !strings.Contains(missing.Body.String(), "<errorCode>714</errorCode>") {
		t.Fatalf("a missing entry was not reported as such: %s", missing.Body.String())
	}

	if response := post(t, gateway, "DeletePortMapping",
		soapBody("DeletePortMapping", "<NewExternalPort>7000</NewExternalPort><NewProtocol>TCP</NewProtocol>")); response.Code != http.StatusOK {
		t.Fatalf("DeletePortMapping = %d %s", response.Code, response.Body.String())
	}
	if len(forwarder.deleted) != 1 || forwarder.deleted[0] != "tcp/7000" {
		t.Fatalf("deleted %+v", forwarder.deleted)
	}
	if len(gateway.Mappings()) != 0 {
		t.Fatalf("mapping survived deletion: %+v", gateway.Mappings())
	}
}

// TestUnknownActionIsAFault keeps the control endpoint from answering 200 to anything
// it does not implement, which would make a client believe an action succeeded.
func TestUnknownActionIsAFault(t *testing.T) {
	gateway := startedGateway(t, &fakeForwarder{})
	defer gateway.close()
	response := post(t, gateway, "SetDefaultConnectionService", "<x/>")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.Code)
	}
	if !strings.Contains(response.Body.String(), "<errorCode>401</errorCode>") {
		t.Fatalf("fault does not name Invalid Action: %s", response.Body.String())
	}
}

// TestStartRequiresAnExternalAddress pins the one option this gateway cannot infer.
func TestStartRequiresAnExternalAddress(t *testing.T) {
	if _, err := New(Options{ListenAddr: "127.0.0.1:0"}); err == nil {
		t.Fatal("New accepted a gateway with no external address")
	}
	if _, err := New(Options{ExternalIP: net.ParseIP("198.51.100.1")}); err == nil {
		t.Fatal("New accepted a gateway with no listen address")
	}
	gateway, err := New(Options{ExternalIP: net.ParseIP("198.51.100.1"), ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if gateway.Location() != "" {
		t.Fatalf("an unstarted gateway reported a location: %q", gateway.Location())
	}
}

// startedGateway returns a gateway whose address is known, without joining the SSDP
// group: unit tests exercise the endpoints directly, and discovery is covered by the
// end-to-end script, which has real interfaces to multicast on.
func startedGateway(t *testing.T, forwarder Forwarder) *Gateway {
	t.Helper()
	gateway := newTestGateway(t, forwarder)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	gateway.listener = listener
	return gateway
}

// post sends one SOAP action to the gateway the way a UPnP client does.
func post(t *testing.T, gateway *Gateway, action, body string) *httptest.ResponseRecorder {
	t.Helper()
	envelope := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
		body + `</s:Body></s:Envelope>`
	request := httptest.NewRequest(http.MethodPost, controlPath, strings.NewReader(envelope))
	request.Header.Set("SOAPAction", `"`+serviceURN+`#`+action+`"`)
	request.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	recorder := httptest.NewRecorder()
	gateway.ServeHTTP(recorder, request)
	return recorder
}

// soapBody wraps an action's arguments in the action element, as a real request does.
func soapBody(action, inner string) string {
	return `<u:` + action + ` xmlns:u="` + serviceURN + `">` + inner + `</u:` + action + `>`
}
