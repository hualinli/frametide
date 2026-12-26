package postgres

import (
	"context"
	"frametide/internal/interaction"
	"gorm.io/gorm"
)

type Cursors struct {
	db   *gorm.DB
	kind interaction.Kind
}

func (s Cursors) Claim(ctx context.Context) ([]interaction.Progress, error) {
	var rows []interaction.Progress
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		if err := db.Raw("UPDATE like_progress SET fence=fence+1 WHERE target_type=? RETURNING *", s.kind.String()).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) != interaction.Partitions {
			return interaction.ErrGap
		}
		for _, p := range rows {
			if p.Epoch != interaction.Epoch || p.PartitionID < 0 || p.PartitionID >= interaction.Partitions {
				return interaction.ErrGap
			}
		}
		return nil
	})
	return rows, err
}
func (s Cursors) Position(ctx context.Context, id int) (interaction.Progress, error) {
	var p interaction.Progress
	err := s.db.WithContext(ctx).Table("like_progress").Where("target_type=?", s.kind.String()).Where("partition_id=?", id).Take(&p).Error
	return p, err
}

func (s Cursors) Positions(ctx context.Context) ([]interaction.Progress, error) {
	var rows []interaction.Progress
	err := s.db.WithContext(ctx).Table("like_progress").Where("target_type=?", s.kind.String()).Find(&rows).Error
	return rows, err
}

func (s Cursors) advance(db *gorm.DB, p interaction.Progress, last string) error {
	r := db.Exec(`UPDATE like_progress SET committed=? WHERE target_type=? AND partition_id=? AND epoch=? AND fence=? AND committed=?`, last, s.kind.String(), p.PartitionID, p.Epoch, p.Fence, p.Committed)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return interaction.ErrProgressConflict
	}
	return nil
}
