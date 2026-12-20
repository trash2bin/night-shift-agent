// sqlguard_nodes.go: рефлексивный обход protobuf-дерева pg_query.
package db

import (
	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func nodeName(node *pg_query.Node) string {
	if node == nil {
		return ""
	}
	message := node.ProtoReflect()
	oneof := message.Descriptor().Oneofs().ByName("node")
	if oneof == nil {
		return ""
	}
	field := message.WhichOneof(oneof)
	if field == nil {
		return ""
	}
	return string(field.Name())
}

// walkTree обходит все узлы дерева, кроме тел вложенных SELECT (их форма запрещена отдельно).
func walkTree(tree *pg_query.ParseResult, visit func(*pg_query.Node) error) error {
	return walkMessages(tree.ProtoReflect(), func(message protoreflect.Message) error {
		node, ok := message.Interface().(*pg_query.Node)
		if !ok {
			return nil
		}
		if nodeName(node) == "" {
			return nil
		}
		return visit(node)
	})
}

// walkMessages обходит все сообщения дерева через рефлексию: ни один узел не проскочит мимо.
func walkMessages(message protoreflect.Message, visit func(protoreflect.Message) error) error {
	if err := visit(message); err != nil {
		return err
	}
	var failure error
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.Kind() != protoreflect.MessageKind {
			return true
		}
		if field.IsList() {
			list := value.List()
			for i := 0; i < list.Len(); i++ {
				if failure = walkMessages(list.Get(i).Message(), visit); failure != nil {
					return false
				}
			}
			return true
		}
		failure = walkMessages(value.Message(), visit)
		return failure == nil
	})
	return failure
}
