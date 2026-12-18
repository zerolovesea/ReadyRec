package trainer

import (
	"errors"
	"math"
)

// A second-order factorization machine. Each latent dimension contributes
// ((v·x)^2 - sum(v_i² x_i²)) / 2, hence inference is linear in feature count.
func (m *model) interaction(x []float64) float64 {
	var total float64
	for _, v := range m.Vectors {
		var dot, squared float64
		for j, y := range x {
			z := v[j] * y
			dot += z
			squared += z * z
		}
		total += (dot*dot - squared) * .5
	}
	return total
}
func (m *model) initVectors() error {
	if m.Config.Params.Factors == 0 {
		return nil
	}
	if len(m.Indices) < 2 {
		return errors.New("FM 至少需要两列通过筛选的输入特征")
	}
	rng := random(m.Config.Params.Seed)
	for k := 0; k < m.Config.Params.Factors; k++ {
		v := make([]float64, len(m.Indices))
		for j := range v {
			v[j] = rng.NormFloat64() * .1 / math.Sqrt(float64(len(v)))
		}
		m.Vectors = append(m.Vectors, v)
	}
	return nil
}
func (m *model) addInteractionGradient(x []float64, g float64, gradient [][]float64) {
	for k, v := range m.Vectors {
		var dot float64
		for j, y := range x {
			dot += v[j] * y
		}
		for j, y := range x {
			gradient[k][j] += g * y * (dot - v[j]*y)
		}
	}
}
