// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testigd

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// ServeHTTP answers the two endpoints a client uses: the device description, and the
// SOAP control URL the description points at.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case descPath:
		g.serveDescription(w)
	case controlPath:
		g.serveControl(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (g *Gateway) serveDescription(w http.ResponseWriter) {
	_, port, err := net.SplitHostPort(g.Addr())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	_, _ = io.WriteString(w, DescriptionXML(g.opts.AdvertiseHost, port, g.opts.UUID))
	g.logf("http: served the device description")
}

// serveControl dispatches one SOAP action. The action name arrives in the SOAPAction
// header, which is the only place a UPnP control request names itself.
func (g *Gateway) serveControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "post only", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	action := actionName(r.Header.Get("SOAPAction"))
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	switch action {
	case "GetExternalIPAddress":
		g.writeSOAP(w, action, "<NewExternalIPAddress>"+g.opts.ExternalIP.String()+"</NewExternalIPAddress>")
	case "GetStatusInfo":
		g.writeSOAP(w, action, "<NewConnectionStatus>Connected</NewConnectionStatus>"+
			"<NewLastConnectionError>ERROR_NONE</NewLastConnectionError><NewUptime>1</NewUptime>")
	case "AddPortMapping":
		g.addPortMapping(w, string(body))
	case "DeletePortMapping":
		g.deletePortMapping(w, string(body))
	case "GetSpecificPortMappingEntry":
		g.describePortMapping(w, string(body))
	default:
		g.writeFault(w, 401, "Invalid Action")
	}
}

// actionName extracts the action from a SOAPAction header of the form
// "urn:schemas-upnp-org:service:WANIPConnection:1#AddPortMapping".
func actionName(header string) string {
	header = strings.Trim(header, `"`)
	_, action, found := strings.Cut(header, "#")
	if !found {
		return header
	}
	return action
}

func (g *Gateway) addPortMapping(w http.ResponseWriter, body string) {
	var args addPortMappingArgs
	if err := soapArgs(body, &args); err != nil {
		g.logf("soap: AddPortMapping arguments unreadable: %v", err)
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	external, err := strconv.Atoi(strings.TrimSpace(args.ExternalPort))
	if err != nil || external <= 0 {
		g.logf("soap: AddPortMapping named no usable external port: %q", args.ExternalPort)
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	internal, err := strconv.Atoi(strings.TrimSpace(args.InternalPort))
	if err != nil || internal <= 0 {
		g.logf("soap: AddPortMapping named no usable internal port: %q", args.InternalPort)
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	protocol := strings.ToUpper(strings.TrimSpace(args.Protocol))
	mapping := Mapping{
		Protocol:       protocol,
		ExternalPort:   external,
		InternalPort:   internal,
		InternalClient: strings.TrimSpace(args.InternalClient),
	}
	if g.opts.Forwarder != nil {
		if err := g.opts.Forwarder.Add(mapping.Protocol, external, internal, mapping.InternalClient); err != nil {
			g.writeFault(w, 718, "ConflictInMappingEntry")
			g.logf("soap: forward %s %d -> %s:%d failed: %v", protocol, external, mapping.InternalClient, internal, err)
			return
		}
	}
	g.mut.Lock()
	g.mappings = append(g.mappings, mapping)
	g.mut.Unlock()
	g.logf("soap: mapped %s %d -> %s:%d", protocol, external, mapping.InternalClient, internal)
	g.writeSOAP(w, "AddPortMapping", "")
}

func (g *Gateway) deletePortMapping(w http.ResponseWriter, body string) {
	var args portOnlyArgs
	if err := soapArgs(body, &args); err != nil {
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	external, err := strconv.Atoi(strings.TrimSpace(args.ExternalPort))
	if err != nil || external <= 0 {
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	protocol := strings.ToUpper(strings.TrimSpace(args.Protocol))
	if g.opts.Forwarder != nil {
		if err := g.opts.Forwarder.Delete(protocol, external); err != nil {
			g.writeFault(w, 714, "NoSuchEntryInArray")
			return
		}
	}
	g.mut.Lock()
	kept := g.mappings[:0]
	for _, mapping := range g.mappings {
		if mapping.Protocol == protocol && mapping.ExternalPort == external {
			continue
		}
		kept = append(kept, mapping)
	}
	g.mappings = kept
	g.mut.Unlock()
	g.logf("soap: deleted %s %d", protocol, external)
	g.writeSOAP(w, "DeletePortMapping", "")
}

func (g *Gateway) describePortMapping(w http.ResponseWriter, body string) {
	var args portOnlyArgs
	if err := soapArgs(body, &args); err != nil {
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	external, err := strconv.Atoi(strings.TrimSpace(args.ExternalPort))
	if err != nil || external <= 0 {
		g.writeFault(w, 402, "Invalid Args")
		return
	}
	protocol := strings.ToUpper(strings.TrimSpace(args.Protocol))
	for _, mapping := range g.Mappings() {
		if mapping.Protocol != protocol || mapping.ExternalPort != external {
			continue
		}
		g.writeSOAP(w, "GetSpecificPortMappingEntry",
			fmt.Sprintf("<NewInternalPort>%d</NewInternalPort>", mapping.InternalPort)+
				"<NewInternalClient>"+mapping.InternalClient+"</NewInternalClient>"+
				"<NewEnabled>1</NewEnabled><NewPortMappingDescription>got</NewPortMappingDescription>"+
				"<NewLeaseDuration>0</NewLeaseDuration>")
		return
	}
	g.writeFault(w, 714, "NoSuchEntryInArray")
}

func (g *Gateway) writeSOAP(w http.ResponseWriter, action, inner string) {
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body><u:`+action+`Response xmlns:u="`+serviceURN+`">`+inner+`</u:`+action+`Response></s:Body>
</s:Envelope>`)
}

func (g *Gateway) writeFault(w http.ResponseWriter, code int, description string) {
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = io.WriteString(w, `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body><s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring>
<detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0">
<errorCode>`+strconv.Itoa(code)+`</errorCode><errorDescription>`+description+`</errorDescription>
</UPnPError></detail></s:Fault></s:Body>
</s:Envelope>`)
	g.logf("soap: fault %d %s", code, description)
}

// addPortMappingArgs is the argument set of the AddPortMapping action, matched by the
// element names a client sends inside the envelope body.
type addPortMappingArgs struct {
	ExternalPort   string `xml:"NewExternalPort"`
	Protocol       string `xml:"NewProtocol"`
	InternalPort   string `xml:"NewInternalPort"`
	InternalClient string `xml:"NewInternalClient"`
}

// portOnlyArgs is the subset shared by the two actions that name a mapping.
type portOnlyArgs struct {
	ExternalPort string `xml:"NewExternalPort"`
	Protocol     string `xml:"NewProtocol"`
}

// soapEnvelope is just enough of a SOAP message to reach the action element inside it.
type soapEnvelope struct {
	Body struct {
		Inner string `xml:",innerxml"`
	} `xml:"Body"`
}

// soapArgs decodes an action's arguments out of a full SOAP envelope. A client sends
// the arguments nested inside <Body>, not at the document root, so the action element
// has to be reached first; unmarshalling the document directly into the argument struct
// silently matches nothing.
func soapArgs(body string, into any) error {
	var envelope soapEnvelope
	if err := xml.Unmarshal([]byte(body), &envelope); err != nil {
		return err
	}
	if strings.TrimSpace(envelope.Body.Inner) == "" {
		return errors.New("soap: empty body")
	}
	return xml.Unmarshal([]byte(envelope.Body.Inner), into)
}
