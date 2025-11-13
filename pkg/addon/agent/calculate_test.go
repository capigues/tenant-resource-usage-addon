package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
)

func TestNormalizeValue(t *testing.T) {
	cases := []struct {
		name           string
		cpuAvailable   float64
		memAvailable   float64
		expectCPUScore int32
		expectMemScore int32
	}{
		{
			name:           "usage = alloc", // Indicating cpuAVailable, memAvailable are all 0
			cpuAvailable:   0,
			memAvailable:   0,
			expectCPUScore: -100,
			expectMemScore: -100,
		},
		{
			name:           "usage < alloc", // Indicating cpuAVailable, memAvailable are all positive
			cpuAvailable:   40,
			memAvailable:   524 * 1024 * 1024 * 1024,
			expectCPUScore: -20,
			expectMemScore: 100,
		},
		{
			name:           "usage > alloc", // Indicating that cpuAvailable, memAvailable are all negative
			cpuAvailable:   -10,
			memAvailable:   -1024 * 1024 * 1024,
			expectCPUScore: -100,
			expectMemScore: -100,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			score := Score{}
			cpuScore, memScore, err := score.normalizeScore(c.cpuAvailable, c.memAvailable)
			require.NoError(t, err)
			assert.Equal(t, c.expectCPUScore, cpuScore)
			assert.Equal(t, c.expectMemScore, memScore)
		})
	}
}

func TestCalculateClusterResources(t *testing.T) {
	node1 := &corev1.Node{
		ObjectMeta: v1.ObjectMeta{
			Name: "node1",
			Labels: map[string]string{
				"node-role.kubernetes.io/worker": "",
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("16"),
				corev1.ResourceMemory: resource.MustParse("32Gi"),
			},
		},
	}

	node2 := &corev1.Node{
		ObjectMeta: v1.ObjectMeta{
			Name: "node2",
			Labels: map[string]string{
				"node-role.kubernetes.io/worker": "",
			},
		},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("32"),
				corev1.ResourceMemory: resource.MustParse("64Gi"),
			},
		},
	}

	testPod := &corev1.Pod{
		ObjectMeta: v1.ObjectMeta{
			Name:      "test",
			Namespace: "default",
			Labels:    map[string]string{"name": "test"},
		},
		Spec: corev1.PodSpec{
			NodeName: "node2",
			Containers: []corev1.Container{
				{
					Name: "test",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("8Gi"),
						},
					},
				},
			},
		},
	}

	clientset := fake.NewSimpleClientset(node1, node2, testPod)
	informerFactory := informers.NewSharedInformerFactory(clientset, 0)
	podInformer := informerFactory.Core().V1().Pods()
	nodeInformer := informerFactory.Core().V1().Nodes()
	podInformer.Informer().GetStore().Add(testPod)
	nodeInformer.Informer().GetStore().Add(node1)
	nodeInformer.Informer().GetStore().Add(node2)

	s := NewScore(nodeInformer, podInformer)

	totalCPUAvailable, err := s.calculateClusterAvailable(string(corev1.ResourceCPU))
	require.NoError(t, err)

	totalMemAvailable, err := s.calculateClusterAvailable(string(corev1.ResourceMemory))
	require.NoError(t, err)

	assert.Equal(t, float64(48), totalCPUAvailable)
	assert.Equal(t, float64(96*1024*1024*1024), totalMemAvailable)
}
