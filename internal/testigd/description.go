// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package testigd

import "strings"

// DescriptionXML returns the device description a UPnP client fetches from the LOCATION
// it got over SSDP.
//
// The shape is dictated by the client parser, not by taste: the root device must claim
// to be an InternetGatewayDevice, and the WANIPConnection service must sit three levels
// down (root → WANDevice → WANConnectionDevice → service) or discovery reports
// "no compatible service descriptions found" and the gateway is invisible.
//
// The URLBase uses the advertised host so the control URL resolves to the address the
// client can actually reach, which behind a NAT is the router's LAN address.
func DescriptionXML(host, port, uuid string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
<specVersion><major>1</major><minor>0</minor></specVersion>
<URLBase>http://`)
	b.WriteString(host)
	b.WriteString(":")
	b.WriteString(port)
	b.WriteString(`</URLBase>
<device>
<deviceType>` + deviceType + `</deviceType>
<friendlyName>got test gateway</friendlyName>
<manufacturer>gittorent</manufacturer>
<manufacturerURL>https://github.com/pijalu/gittorent</manufacturerURL>
<modelDescription>UPnP gateway for end-to-end tests</modelDescription>
<modelName>testigd</modelName>
<UDN>uuid:` + uuid + `</UDN>
<deviceList>
<device>
<deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
<friendlyName>WAN</friendlyName>
<UDN>uuid:` + uuid + `-wan</UDN>
<deviceList>
<device>
<deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
<friendlyName>WANConnection</friendlyName>
<UDN>uuid:` + uuid + `-conn</UDN>
<serviceList>
<service>
<serviceType>` + serviceURN + `</serviceType>
<serviceId>urn:upnp-org:serviceId:WANIPConn1</serviceId>
<SCPDURL>/WANIPConnection.xml</SCPDURL>
<controlURL>` + controlPath + `</controlURL>
<eventSubURL>/event</eventSubURL>
</service>
</serviceList>
</device>
</deviceList>
</device>
</deviceList>
</device>
</root>
`)
	return b.String()
}
