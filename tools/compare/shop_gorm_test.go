package compare

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GormOrder is an Order with GORM's soft delete.
type GormOrder struct {
	ID         int64 `gorm:"primaryKey"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
	DeletedAt  gorm.DeletedAt
	CustomerID int64
	Customer   *Customer
	Status     string
	PlacedAt   time.Time
	Total      int64
	Note       string
	Version    int
	Items      []Item `gorm:"foreignKey:OrderID"`
}

func (GormOrder) TableName() string { return "orders" }

// BeforeSave is GORM's hook for an insert and an update.
func (o *GormOrder) BeforeSave(*gorm.DB) error { return checkOrder(o.CustomerID, o.Total, &o.Note) }

type gormShop struct{ db *gorm.DB }

func (s *gormShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	var (
		out   pageOf
		found []*GormOrder
	)

	paid := func(db *gorm.DB) *gorm.DB {
		return db.Model(&GormOrder{}).
			Joins("JOIN customers ON customers.id = orders.customer_id AND customers.tier = ?", "gold").
			Where("orders.status = ?", "paid")
	}

	db := s.db.WithContext(ctx)

	if err := db.Scopes(paid).Count(&out.total).Error; err != nil {
		return 0, out, err
	}

	err := db.Scopes(paid).
		Preload("Customer").
		Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("items.id") }).
		Preload("Items.Product").
		Order("orders.placed_at DESC, orders.id DESC").
		Limit(pageSize).
		Offset((number - 1) * pageSize).
		Find(&found).
		Error
	if err != nil {
		return 0, out, err
	}

	if describe {
		for _, o := range found {
			out.describe([]*Order{{
				ID:       o.ID,
				Customer: o.Customer,
				Note:     o.Note,
				Items:    o.Items,
			}})
		}
	}

	return len(found), out, nil
}

func (s *gormShop) checkout(ctx context.Context, customer int64, ids []int64) (int64, error) {
	var order GormOrder

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var c Customer
		if err := tx.First(&c, customer).Error; err != nil {
			return err
		}

		var found []*Product
		if err := tx.Where("id IN ?", ids).Find(&found).Error; err != nil {
			return err
		}

		byID := make(map[int64]*Product, len(found))

		for _, p := range found {
			byID[p.ID] = p
		}

		order = GormOrder{
			CustomerID: c.ID,
			Status:     "new",
			PlacedAt:   time.Now(),
			Note:       " by hand ",
			Version:    1,
		}

		for _, id := range ids {
			taken := tx.Model(&Product{}).
				Where("id = ? AND stock >= ?", id, 1).
				Update("stock", gorm.Expr("stock - ?", 1))

			if taken.Error != nil {
				return taken.Error
			}

			if taken.RowsAffected != 1 {
				return errOutOfStock
			}

			order.Total += byID[id].Price

			order.Items = append(
				order.Items,
				Item{ProductID: id, Quantity: 1, Price: byID[id].Price},
			)
		}

		return tx.Create(&order).Error
	})

	return order.ID, err
}

func (s *gormShop) edit(ctx context.Context, id, quantity int64) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o GormOrder
		if err := tx.
			Preload("Items", func(db *gorm.DB) *gorm.DB { return db.Order("items.id") }).
			First(&o, id).
			Error; err != nil {
			return err
		}

		last := o.Items[len(o.Items)-1]

		added := Item{
			OrderID:   id,
			ProductID: quantity,
			Quantity:  1,
			Price:     100,
		}

		o.Items[0].Quantity = quantity
		o.Items[len(o.Items)-1] = added
		o.Note = " edited "
		o.Total = 0

		for _, i := range o.Items {
			o.Total += i.Quantity * i.Price
		}

		read := o.Version
		o.Version++

		saved := tx.Model(&o).
			Omit(clause.Associations).
			Where("version = ?", read).
			Select("total", "note", "version", "updated_at").
			Updates(&o)

		if saved.Error != nil {
			return saved.Error
		}

		if saved.RowsAffected != 1 {
			return errStale
		}

		if err := tx.Model(&o.Items[0]).Update("quantity", quantity).Error; err != nil {
			return err
		}

		if err := tx.Delete(&last).Error; err != nil {
			return err
		}

		return tx.Omit(clause.Associations).Create(&added).Error
	})
}

func (s *gormShop) best(ctx context.Context) ([]Best, error) {
	var out []Best

	err := s.db.WithContext(ctx).
		Model(&Item{}).
		Select("products.name, sum(items.quantity) AS units, sum(items.quantity * items.price) AS revenue").
		Joins("JOIN orders ON orders.id = items.order_id AND orders.deleted_at IS NULL").
		Joins("JOIN products ON products.id = items.product_id").
		Where("orders.status = ?", "sent").
		Group("products.id, products.name").
		Order("revenue DESC, products.name").
		Limit(10).
		Scan(&out).
		Error

	return out, err
}

func (s *gormShop) list(ctx context.Context, f filter) ([]Line, error) {
	q := s.db.WithContext(ctx).
		Model(&GormOrder{}).
		Select("orders.id, customers.name AS customer, orders.total, orders.placed_at").
		Joins("JOIN customers ON customers.id = orders.customer_id")

	if f.status != "" {
		q = q.Where("orders.status = ?", f.status)
	}

	if f.least > 0 {
		q = q.Where("orders.total >= ?", f.least)
	}

	if f.customer != "" {
		q = q.Where("customers.name LIKE ?", "%"+f.customer+"%")
	}

	var out []Line

	err := q.Order("orders.placed_at DESC, orders.id DESC").Limit(pageSize).Scan(&out).Error

	return out, err
}

func (s *gormShop) upsert(ctx context.Context, products []*Product) error {
	return s.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "sku"}},
			DoUpdates: clause.AssignmentColumns([]string{"price"}),
		}).
		Create(&products).
		Error
}

// reprice saves the slice, which GORM writes as one upsert of every column.
func (s *gormShop) reprice(ctx context.Context, price func(id int64) int64) error {
	var found []*Product
	if err := s.db.WithContext(ctx).Find(&found, "id <= ?", batch).Error; err != nil {
		return err
	}

	for _, p := range found {
		p.Price = price(p.ID)
	}

	return s.db.WithContext(ctx).Save(&found).Error
}
