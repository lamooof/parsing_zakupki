package eis

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
	"zakupki-parser/database"
	"zakupki-parser/source"
)

const fileLimit = 128 << 20

var noticeNumber = regexp.MustCompile(`^[0-9]{11,25}$`)

type element struct {
	XMLName  xml.Name
	Text     string    `xml:",chardata"`
	Children []element `xml:",any"`
}

func (e element) text(paths ...string) string {
	for _, path := range paths {
		if value := e.at(strings.Split(path, "/")); value != "" {
			return value
		}
	}
	return ""
}

func (e element) at(path []string) string {
	if len(path) == 0 {
		return strings.Join(strings.Fields(e.Text), " ")
	}
	for _, child := range e.Children {
		if child.XMLName.Local == path[0] {
			if text := child.at(path[1:]); text != "" {
				return text
			}
		}
	}
	return ""
}

func DecodeArchive(data []byte, kind, region string, emit func(database.EISNotice) error) error {
	law, _, _ := strings.Cut(kind, ":")
	return decodeArchive(data, kind, func(n element) error {
		if law == "223" {
			return decodeNotices223(n, region, emit)
		}
		record, err := parseNotice(n, law, region)
		if err != nil {
			return fmt.Errorf("извещение %s: %w", kind, err)
		}
		return emit(record)
	})
}

func decodeArchive(data []byte, kind string, emit func(element) error) error {
	law, doc, _ := strings.Cut(kind, ":")
	return decodeZIP(data, fileLimit, func(dec *xml.Decoder) error {
		matched := false
		for {
			var node element
			if err := dec.Decode(&node); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				return fmt.Errorf("ошибка XML в архиве ЕИС: %w", err)
			}
			if err := visitRecords(node, law, doc, emit, &matched); err != nil {
				return err
			}
		}
		if !matched {
			return fmt.Errorf("в XML ЕИС отсутствует документ %s", doc)
		}
		return nil
	})
}

func decodeZIP(data []byte, maxXML uint64, decode func(*xml.Decoder) error) error {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return errors.New("ЕИС пока не вернула ZIP-архив")
	}
	var size uint64
	count := 0
	for _, f := range r.File {
		if !strings.EqualFold(filepath.Ext(f.Name), ".xml") || f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > maxXML || size+f.UncompressedSize64 > maxXML*8 {
			return errors.New("превышен лимит распаковки архива ЕИС")
		}
		size += f.UncompressedSize64
		if err := decodeFile(f, decode); err != nil {
			return err
		}
		count++
	}
	if count == 0 {
		return errors.New("в архиве ЕИС отсутствуют XML-документы")
	}
	return nil
}

func decodeFile(f *zip.File, decode func(*xml.Decoder) error) error {
	input, err := f.Open()
	if err != nil {
		return fmt.Errorf("открытие XML из архива ЕИС: %w", err)
	}
	defer input.Close()
	dec := xml.NewDecoder(input)
	dec.CharsetReader = charset.NewReaderLabel
	return decode(dec)
}

func visitRecords(node element, law, doc string, emit func(element) error, matched *bool) error {
	name := node.XMLName.Local
	if name == doc || (law == "223" && doc == "purchaseNotice" && strings.HasPrefix(name, "purchaseNotice") &&
		!strings.Contains(strings.ToLower(name), "cancel")) {
		*matched = true
		return emit(node)
	}
	for _, child := range node.Children {
		if err := visitRecords(child, law, doc, emit, matched); err != nil {
			return err
		}
	}
	return nil
}

func parseNotice(n element, law, region string) (database.EISNotice, error) {
	number := n.text("purchaseNumber", "commonInfo/purchaseNumber", "notificationInfo/purchaseNumber", "registrationNumber", "regNumber", "regNum", "purchaseInfo/registrationNumber", "body/purchaseNoticeData/registrationNumber")
	if !noticeNumber.MatchString(number) {
		return database.EISNotice{}, errors.New("отсутствует реестровый номер")
	}
	published := n.text("publishDTInEIS", "publishDT", "publishDateTime", "publishDate", "publicationDate", "commonInfo/publishDTInEIS", "notificationInfo/publishDT", "body/purchaseNoticeData/publicationDateTime", "purchaseNoticeData/publicationDateTime", "publicationDateTime")
	updated := n.text("versionInfo/publishDTInEIS", "modificationDate", "updateDate", "docPublishDate", "docPublishDateTime", "commonInfo/docPublishDate", "createDateTime", "docCreateDate")
	if updated == "" {
		updated = published
	}
	revision := source.ParseDeadline(updated, "").At
	if revision == nil {
		revision = source.Date(updated)
	}
	if revision == nil {
		return database.EISNotice{}, errors.New("отсутствует дата публикации редакции")
	}
	if strings.Contains(strings.ToLower(n.XMLName.Local), "cancel") {
		return database.EISNotice{Tender: database.Tender{PurchaseNumber: number}, Revision: *revision, Cancelled: true}, nil
	}
	date := source.Date(published)
	if date == nil {
		return database.EISNotice{}, errors.New("отсутствует дата публикации")
	}
	title := n.text("purchaseObjectInfo", "purchaseObjectInfo/name", "commonInfo/purchaseObjectInfo", "notificationInfo/purchaseObjectInfo", "name", "purchaseName", "purchaseInfo/name", "body/purchaseNoticeData/name", "purchaseNoticeData/name")
	deadline := n.text("notificationInfo/procedureInfo/collectingInfo/endDT", "procedureInfo/collecting/endDT", "procedureInfo/collecting/endDate", "procedureInfo/applicationSubmission/endDT", "procedureInfo/applicationSubmission/endDate", "collecting/endDT", "collecting/endDate", "procedureInfo/submissionCloseDateTime", "submissionCloseDateTime", "body/purchaseNoticeData/submissionCloseDateTime", "purchaseNoticeData/submissionCloseDateTime", "endDate")
	if deadline == "" {
		deadline = n.text("submissionCloseDate")
	}
	priceText := n.text("notificationInfo/contractConditionsInfo/maxPriceInfo/maxPrice", "maxPrice", "lot/maxPrice", "lot/lotData/initialSum", "customerRequirements/customerRequirement/maxPrice", "purchaseObjectsInfo/maxPrice")
	price, _ := database.NormalizePrice(priceText)
	status := n.text("status/name", "status", "state")
	if source.Stage(status) == "unknown" && deadline != "" {
		status = "Подача заявок"
	}
	customer := n.text("notificationInfo/customerRequirementsInfo/customerRequirementInfo/customer/fullName", "customer/fullName", "customer/organizationInfo/fullName", "customerRequirements/customerRequirement/customer/fullName", "customerRequirements/customerRequirement/customerInfo/fullName", "purchaseResponsible/responsibleOrg/fullName", "customer/mainInfo/fullName", "body/purchaseNoticeData/customer/mainInfo/fullName", "purchaseNoticeData/customer/mainInfo/fullName")
	t := database.Tender{
		PurchaseNumber: number, Title: title, Customer: customer, Price: price, NMCK: price, PriceString: priceText,
		PublishDate: date.Format(time.DateOnly), EndDate: deadline, UpdateDate: revision.Format(time.RFC3339Nano),
		Status: status, URL: noticeURL(n.XMLName.Local, law, number), Law: law + "-ФЗ", Region: region,
		ProcedureType:     n.text("commonInfo/placingWay/name", "placingWay/name", "purchaseMethod/name"),
		ObjectDescription: n.text("purchaseObjectsInfo/purchaseObjectInfo/name"),
		CustomerINN:       n.text("customer/INN", "customer/organizationInfo/INN", "purchaseResponsible/responsibleOrg/INN", "customer/mainInfo/inn"),
		IKZ:               n.text("notificationInfo/customerRequirementsInfo/customerRequirementInfo/contractConditionsInfo/IKZInfo/purchaseCode", "IKZ", "ikz", "commonInfo/IKZ"),
	}
	if len(t.IKZ) == 36 && t.CustomerINN == "" {
		t.CustomerINN = t.IKZ[3:13]
	}
	for _, file := range n.children("attachmentsInfo", "attachmentInfo") {
		raw := file.text("url")
		if u, err := url.Parse(raw); err == nil && eisURL(u) {
			t.Documents = append(t.Documents, database.Document{Name: file.text("fileName"), URL: raw, Source: "ЕИС"})
		}
	}
	return database.EISNotice{Tender: t, Revision: *revision}, database.Validate(t)
}

func noticeURL(kind, law, number string) string {
	const base = "https://zakupki.gov.ru"
	if law == "223" {
		return base + "/223/purchase/public/purchase/info/common-info.html?regNumber=" + url.QueryEscape(number)
	}
	path := map[string]string{"epNotificationEF2020": "ea20", "epNotificationEOK2020": "ok20", "epNotificationEZK2020": "zk20"}[kind]
	if path != "" {
		return base + "/epz/order/notice/" + path + "/view/common-info.html?regNumber=" + url.QueryEscape(number)
	}
	return base + "/epz/order/extendedsearch/results.html?searchString=" + url.QueryEscape(number)
}
