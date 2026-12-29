package cn.iyque.service.impl;

import cn.iyque.dao.IYqueMaterialDao;
import cn.iyque.entity.IYqueMaterial;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.mockito.ArgumentCaptor;
import org.mockito.Captor;
import org.mockito.InjectMocks;
import org.mockito.Mock;
import org.mockito.junit.jupiter.MockitoExtension;
import org.springframework.data.domain.PageRequest;
import org.springframework.data.jpa.domain.Specification;

import javax.persistence.criteria.CriteriaBuilder;
import javax.persistence.criteria.Expression;
import javax.persistence.criteria.Path;
import javax.persistence.criteria.Predicate;
import javax.persistence.criteria.Root;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.*;

@ExtendWith(MockitoExtension.class)
class IYqueMaterialServiceImplTest {
    @Mock private IYqueMaterialDao materials;
    @InjectMocks private IYqueMaterialServiceImpl service;
    @Captor private ArgumentCaptor<Specification<IYqueMaterial>> specification;
    @Mock private Root<IYqueMaterial> root;
    @Mock private CriteriaBuilder builder;
    @Mock private Path<Long> id;
    @Mock private Path<String> categoryId;
    @Mock private Expression<String> category;
    private final PageRequest page = PageRequest.of(0, 10);

    @Test
    void exactIdIsCombinedWithTheExistingCategoryFilter() {
        Long materialId = 9007199254740993L;
        Predicate matchingId = mock(Predicate.class);
        Predicate matchingCategory = mock(Predicate.class);
        Predicate both = mock(Predicate.class);
        when(root.<Long>get("id")).thenReturn(id);
        when(builder.equal(id, materialId)).thenReturn(matchingId);
        when(root.<String>get("categoryId")).thenReturn(categoryId);
        when(builder.lower(categoryId)).thenReturn(category);
        when(builder.equal(category, "news")).thenReturn(matchingCategory);
        when(builder.and(matchingId, matchingCategory)).thenReturn(both);

        service.findAll(IYqueMaterial.builder().id(materialId).categoryId("news").build(), page);

        verify(materials).findAll(specification.capture(), same(page));
        assertThat(specification.getValue().toPredicate(root, null, builder)).isSameAs(both);
    }

    @Test
    void ordinaryListWithoutAnIdStillHasNoIdRestriction() {
        service.findAll(new IYqueMaterial(), page);

        verify(materials).findAll(specification.capture(), same(page));
        assertThat(specification.getValue().toPredicate(root, null, builder)).isNull();
        verifyNoInteractions(root, builder);
    }
}
