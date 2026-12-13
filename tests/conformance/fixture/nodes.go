package fixture

import "github.com/skudra-go/ant"

// Node is a tree, for recursive queries.
type Node struct {
	ID       int64
	ParentID *int64
	Name     string
	Parent   *Node
	Children []Node
}

func (Node) Configure(b *ant.ModelBuilder[Node]) {
	b.Table("conf_nodes")
}

// NodeDB is a context with the conf_nodes table.
type NodeDB struct {
	ant.Context
	Nodes ant.Table[Node]
}

// Nodes are the field probes of Node.
var Nodes = ant.Fields[Node]()
