package reflexion

import (
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type javaImportDecl struct {
	path       string
	isStatic   bool
	isWildcard bool
}

type javaFileRecord struct {
	rel              string
	comp             string
	pkg              string
	declaredTypes    map[string]bool
	imports          []javaImportDecl
	referencedTypes  map[string]struct{}
	qualifiedRefs    map[string]struct{}
	kafkaListenerRaw []string
	kafkaSendRaw     []string
}

var springMappingAnns = []string{"RequestMapping", "GetMapping", "PostMapping", "PutMapping", "DeleteMapping", "PatchMapping"}

// indexJavaFile executes Pass 1 for a single prod .java file:
// indexes package + types into jvmIdx and collects Spring HTTP / Kafka signals.
func (c *reflexionCollector) indexJavaFile(rel, fromComp string) {
	data, tree, grammar := c.parseSource(rel, fromComp, langast.LangJava)
	if tree == nil {
		return
	}
	defer tree.Release()

	rec := javaFileRecord{
		rel:             rel,
		comp:            fromComp,
		declaredTypes:   make(map[string]bool),
		referencedTypes: make(map[string]struct{}),
		qualifiedRefs:   make(map[string]struct{}),
	}
	root := tree.RootNode()
	for i := range root.NamedChildCount() {
		ch := root.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(grammar) {
		case "package_declaration":
			rec.pkg = langast.FirstChildTextByTypes(ch, grammar, data, "scoped_identifier", "identifier")
			c.jvmIdx.addPackage(rec.pkg, fromComp)
		case "import_declaration":
			if imp, ok := parseJavaImportNode(ch, grammar, data); ok {
				rec.imports = append(rec.imports, imp)
			}
		case "class_declaration", "interface_declaration", "record_declaration", "enum_declaration", "annotation_type_declaration":
			c.indexJavaTypeDecl(ch, grammar, data, "", &rec)
		}
	}

	hasHTTPClient := javaImportsMatch(rec.imports, "RestClient", "WebClient", "RestTemplate", "org.springframework.web.client", "org.springframework.web.reactive")
	hasKafka := javaImportsMatch(rec.imports, "KafkaTemplate", "ProducerRecord", "StreamBridge", "org.springframework.kafka", "org.apache.kafka")
	collectJavaBodySignals(root, grammar, data, &rec, hasHTTPClient, hasKafka, func(route string) {
		c.recordConsumer(fromComp, rel, route, "http")
	})
	c.javaFiles = append(c.javaFiles, rec)
}

func (c *reflexionCollector) indexJavaTypeDecl(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, outerPrefix string, rec *javaFileRecord) {
	name := langast.FieldText(node, "name", lang, src)
	if name == "" {
		return
	}
	fullType := name
	if outerPrefix != "" {
		fullType = outerPrefix + "." + name
	}
	if outerPrefix == "" {
		rec.declaredTypes[name] = true
	}
	c.jvmIdx.addType(rec.pkg, fullType, rec.comp, outerPrefix == "")

	anns := extractJavaAnnotations(node, lang, src)
	isController := hasJavaAnnotation(anns, "RestController", "Controller")
	isFeign := hasJavaAnnotation(anns, "FeignClient")
	classPrefixes := defaultNonEmpty(extractJavaAnnotationStrings(anns, []string{"RequestMapping"}, []string{"value", "path"}, lang, src))
	feignPrefixes := defaultNonEmpty(extractJavaAnnotationStrings(anns, []string{"FeignClient"}, []string{"path", "url"}, lang, src))
	rec.kafkaListenerRaw = append(rec.kafkaListenerRaw, extractJavaAnnotationStrings(anns, []string{"KafkaListener"}, []string{"topics", "value", "topicPattern"}, lang, src)...)

	body := node.ChildByFieldName("body", lang)
	if body == nil {
		return
	}
	for i := range body.NamedChildCount() {
		member := body.NamedChild(i)
		if member == nil {
			continue
		}
		switch member.Type(lang) {
		case "class_declaration", "interface_declaration", "record_declaration", "enum_declaration", "annotation_type_declaration":
			c.indexJavaTypeDecl(member, lang, src, fullType, rec)
		case "field_declaration":
			c.indexJavaStringConstants(member, lang, src, rec.pkg, fullType)
		case "method_declaration":
			c.indexJavaMethodAnnotations(member, lang, src, isController, classPrefixes, isFeign, feignPrefixes, rec)
		}
	}
}

func (c *reflexionCollector) indexJavaMethodAnnotations(method *gotreesitter.Node, lang *gotreesitter.Language, src []byte, isController bool, classPrefixes []string, isFeign bool, feignPrefixes []string, rec *javaFileRecord) {
	anns := extractJavaAnnotations(method, lang, src)
	if len(anns) == 0 {
		return
	}
	if (isController || isFeign) && hasJavaAnnotation(anns, springMappingAnns...) {
		methodPaths := defaultNonEmpty(extractJavaAnnotationStrings(anns, springMappingAnns, []string{"value", "path"}, lang, src))
		prefixes := classPrefixes
		if isFeign {
			prefixes = feignPrefixes
		}
		for _, base := range prefixes {
			for _, sub := range methodPaths {
				if route := normalizeJavaHTTPRoute(joinJavaPaths(base, sub)); route != "" {
					if isController {
						c.recordProvider(rec.comp, rec.rel, route)
					}
					if isFeign {
						c.recordConsumer(rec.comp, rec.rel, route, "http")
					}
				}
			}
		}
	}
	rec.kafkaListenerRaw = append(rec.kafkaListenerRaw, extractJavaAnnotationStrings(anns, []string{"KafkaListener"}, []string{"topics", "value", "topicPattern"}, lang, src)...)
}

func (c *reflexionCollector) indexJavaStringConstants(field *gotreesitter.Node, lang *gotreesitter.Language, src []byte, pkg, ownerType string) {
	typText := langast.FieldText(field, "type", lang, src)
	if typText != "String" && typText != "java.lang.String" {
		return
	}
	for i := range field.NamedChildCount() {
		ch := field.NamedChild(i)
		if ch == nil || ch.Type(lang) != "variable_declarator" {
			continue
		}
		name := langast.FieldText(ch, "name", lang, src)
		valNode := ch.ChildByFieldName("value", lang)
		if name == "" || valNode == nil {
			continue
		}
		if val, ok := unquoteASTString(valNode.Text(src)); ok && val != "" {
			c.jvmIdx.stringConstants[ownerType+"."+name] = val
			if pkg != "" {
				c.jvmIdx.stringConstants[pkg+"."+ownerType+"."+name] = val
			}
			if _, exists := c.jvmIdx.stringConstants[name]; !exists {
				c.jvmIdx.stringConstants[name] = val
			}
		}
	}
}

func collectJavaBodySignals(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, rec *javaFileRecord, hasHTTPClient, hasKafka bool, onHTTPRoute func(string)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "package_declaration", "import_declaration", "line_comment", "block_comment":
		return
	case "type_identifier":
		if id := strings.TrimSpace(node.Text(src)); id != "" {
			rec.referencedTypes[id] = struct{}{}
		}
	case "scoped_type_identifier":
		if full := strings.TrimSpace(node.Text(src)); full != "" {
			rec.qualifiedRefs[full] = struct{}{}
			if first, _, ok := strings.Cut(full, "."); ok {
				rec.referencedTypes[first] = struct{}{}
			}
		}
	case "field_access":
		if obj := node.ChildByFieldName("object", lang); obj != nil && obj.Type(lang) == "identifier" {
			if id := strings.TrimSpace(obj.Text(src)); isCapitalizedIdent(id) {
				rec.referencedTypes[id] = struct{}{}
			}
		}
	case "method_invocation":
		if obj := node.ChildByFieldName("object", lang); obj != nil && obj.Type(lang) == "identifier" {
			if id := strings.TrimSpace(obj.Text(src)); isCapitalizedIdent(id) {
				rec.referencedTypes[id] = struct{}{}
			}
		}
		inspectJavaMethodCall(node, lang, src, rec, hasHTTPClient, hasKafka, onHTTPRoute)
	case "object_creation_expression":
		if strings.Contains(langast.FieldText(node, "type", lang, src), "ProducerRecord") {
			if args := node.ChildByFieldName("arguments", lang); args != nil && args.NamedChildCount() > 0 {
				if raw := strings.TrimSpace(args.NamedChild(0).Text(src)); raw != "" {
					rec.kafkaSendRaw = append(rec.kafkaSendRaw, raw)
				}
			}
		}
	}
	for i := range node.NamedChildCount() {
		collectJavaBodySignals(node.NamedChild(i), lang, src, rec, hasHTTPClient, hasKafka, onHTTPRoute)
	}
}

func inspectJavaMethodCall(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, rec *javaFileRecord, hasHTTPClient, hasKafka bool, onHTTPRoute func(string)) {
	name := langast.FieldText(node, "name", lang, src)
	args := node.ChildByFieldName("arguments", lang)
	if name == "" || args == nil || args.NamedChildCount() == 0 {
		return
	}
	objText := strings.ToLower(langast.FieldText(node, "object", lang, src))
	isHTTPCall := false
	switch name {
	case "uri":
		isHTTPCall = hasHTTPClient || strings.Contains(objText, "restclient") || strings.Contains(objText, "webclient")
	case "getForObject", "getForEntity", "postForObject", "postForEntity", "patchForObject", "exchange", "execute":
		isHTTPCall = hasHTTPClient || strings.Contains(objText, "resttemplate") || strings.Contains(objText, "restclient")
	case "put", "delete":
		isHTTPCall = strings.Contains(objText, "resttemplate")
	}
	if isHTTPCall {
		rawURL := javaExtractStringExpr(args.NamedChild(0), lang, src)
		if base := extractChainedBaseURL(node.ChildByFieldName("object", lang), lang, src); base != "" {
			rawURL = joinJavaPaths(base, rawURL)
		}
		if route := normalizeJavaHTTPRoute(rawURL); route != "" {
			onHTTPRoute(route)
		}
	}
	if name == "send" && (hasKafka || strings.Contains(objText, "kafka") || strings.Contains(objText, "producer") || strings.Contains(objText, "streambridge")) {
		if raw := strings.TrimSpace(args.NamedChild(0).Text(src)); raw != "" {
			rec.kafkaSendRaw = append(rec.kafkaSendRaw, raw)
		}
	}
}

func extractChainedBaseURL(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	for cur := node; cur != nil && cur.Type(lang) == "method_invocation"; cur = cur.ChildByFieldName("object", lang) {
		if langast.FieldText(cur, "name", lang, src) == "baseUrl" {
			if args := cur.ChildByFieldName("arguments", lang); args != nil && args.NamedChildCount() > 0 {
				return javaExtractStringExpr(args.NamedChild(0), lang, src)
			}
		}
	}
	return ""
}

// resolveJavaPass2 executes Pass 2 across all indexed prod .java files using the complete jvmIdx.
func (c *reflexionCollector) resolveJavaPass2() {
	for _, f := range c.javaFiles {
		for _, rawTopic := range f.kafkaListenerRaw {
			if topic := normalizeMessagingTopic(c.jvmIdx.resolveConstant(rawTopic)); topic != "" {
				c.recordMessagingProvider(f.comp, f.rel, topic)
			}
		}
	}
	for _, f := range c.javaFiles {
		for _, rawTopic := range f.kafkaSendRaw {
			if topic := normalizeMessagingTopic(c.jvmIdx.resolveConstant(rawTopic)); topic != "" {
				c.recordMessagingConsumer(f.comp, f.rel, topic)
			}
		}
		c.resolveJavaFileImports(f)
	}
}

func (c *reflexionCollector) resolveJavaFileImports(f javaFileRecord) {
	explicitSimple := make(map[string]bool)
	for _, imp := range f.imports {
		switch {
		case imp.isStatic:
			c.resolveJavaStaticImport(f, imp)
		case imp.isWildcard:
			c.resolveJVMWildcard(f.comp, f.rel, imp.path, "java_import", f.referencedTypes)
		default:
			if dot := strings.LastIndexByte(imp.path, '.'); dot >= 0 {
				explicitSimple[imp.path[dot+1:]] = true
			}
			if toComp := c.jvmIdx.fqcnToComp[imp.path]; toComp != "" && toComp != f.comp {
				c.record(f.comp, toComp, "java_import", f.rel+" -> "+imp.path)
			}
		}
	}
	for full := range f.qualifiedRefs {
		if toComp := c.jvmIdx.fqcnToComp[full]; toComp != "" && toComp != f.comp {
			c.record(f.comp, toComp, "java_import", f.rel+" -> "+full)
		}
	}
	c.resolveJVMSamePackage(f.comp, f.rel, f.pkg, "java_import", f.declaredTypes, explicitSimple, f.referencedTypes)
}

func (c *reflexionCollector) resolveJavaStaticImport(f javaFileRecord, imp javaImportDecl) {
	if imp.isWildcard {
		if toComp := c.jvmIdx.fqcnToComp[imp.path]; toComp != "" && toComp != f.comp {
			c.record(f.comp, toComp, "java_import", f.rel+" [static] -> "+imp.path+".*")
		}
		return
	}
	for candidate := imp.path; ; {
		dot := strings.LastIndexByte(candidate, '.')
		if dot <= 0 {
			return
		}
		candidate = candidate[:dot]
		if toComp := c.jvmIdx.fqcnToComp[candidate]; toComp != "" {
			if toComp != f.comp {
				c.record(f.comp, toComp, "java_import", f.rel+" [static] -> "+imp.path)
			}
			return
		}
	}
}

func (c *reflexionCollector) resolveJVMWildcard(fromComp, rel, pkg, signal string, refs map[string]struct{}) {
	comps := c.jvmIdx.pkgToComps[pkg]
	if len(comps) == 0 {
		return
	}
	matched := false
	pkgTypes := c.jvmIdx.pkgTypeToComp[pkg]
	for ident := range refs {
		if toComp := pkgTypes[ident]; toComp != "" && toComp != fromComp {
			c.record(fromComp, toComp, signal, rel+" ["+pkg+".* -> "+ident+"]")
			matched = true
		}
	}
	if !matched && len(comps) == 1 {
		for toComp := range comps {
			if toComp != "" && toComp != fromComp {
				c.record(fromComp, toComp, signal, rel+" -> "+pkg+".*")
			}
		}
	}
}

func (c *reflexionCollector) resolveJVMSamePackage(fromComp, rel, pkg, signal string, declared, explicitSimple map[string]bool, refs map[string]struct{}) {
	if pkg == "" || len(c.jvmIdx.pkgToComps[pkg]) <= 1 {
		return
	}
	pkgTypes := c.jvmIdx.pkgTypeToComp[pkg]
	for ident := range refs {
		if declared[ident] || explicitSimple[ident] {
			continue
		}
		if toComp := pkgTypes[ident]; toComp != "" && toComp != fromComp {
			c.record(fromComp, toComp, signal, rel+" [same-pkg] -> "+pkg+"."+ident)
		}
	}
}
