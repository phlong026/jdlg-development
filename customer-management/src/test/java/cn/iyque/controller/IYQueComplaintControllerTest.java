package cn.iyque.controller;

import cn.iyque.constant.HttpStatus;
import cn.iyque.dao.IYQueComplaintAnnexDao;
import cn.iyque.dao.IYQueComplaintDao;
import cn.iyque.domain.ResponseResult;
import cn.iyque.entity.IYQueComplain;
import cn.iyque.entity.IYqueComplainAnnex;
import cn.iyque.service.impl.IYQueComplaintServiceImpl;
import cn.iyque.utils.JwtUtils;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.NullAndEmptySource;
import org.junit.jupiter.params.provider.ValueSource;
import org.mockito.ArgumentCaptor;
import org.mockito.Captor;
import org.mockito.InjectMocks;
import org.mockito.Mock;
import org.mockito.junit.jupiter.MockitoExtension;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.web.context.request.RequestContextHolder;
import org.springframework.web.context.request.ServletRequestAttributes;

import java.util.Date;
import java.util.List;
import java.util.Optional;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.*;

@ExtendWith(MockitoExtension.class)
class IYQueComplaintControllerTest {
    @Mock private IYQueComplaintDao complaints;
    @Mock private IYQueComplaintAnnexDao annexes;
    @InjectMocks private IYQueComplaintServiceImpl service;
    @Captor private ArgumentCaptor<List<IYqueComplainAnnex>> savedAnnexes;
    private final IYQueComplaintController controller = new IYQueComplaintController();
    private final IYQueComplain original = IYQueComplain.builder().id(42L).handleState(1)
            .complainTime(new Date(123000L)).complainType(102)
            .complainUserContent("原投诉").complainUserPhone("原联系方式").build();

    @BeforeEach
    void login() {
        controller.queComplaintService = service;
        MockHttpServletRequest request = new MockHttpServletRequest();
        request.addHeader("Authorization", "Bearer " + JwtUtils.generateToken("operator"));
        RequestContextHolder.setRequestAttributes(new ServletRequestAttributes(request));
    }

    @AfterEach
    void clearRequest() {
        RequestContextHolder.resetRequestAttributes();
    }

    @Test
    void partialMobileRequestPreservesTheComplaintAndUsesTheLoggedInOperator() {
        when(complaints.findForUpdateById(42L)).thenReturn(Optional.of(original));
        IYQueComplain request = new IYQueComplain();
        request.setId(42L);
        request.setHandleContent("已回访");
        request.setHandleWeUserId("forged");
        request.setHandleTime(new Date(1L));
        request.setHandleState(1);

        ResponseResult<?> result = controller.handleComplaint(request);

        assertThat(result.getCode()).isEqualTo(HttpStatus.SUCCESS);
        ArgumentCaptor<IYQueComplain> saved = ArgumentCaptor.forClass(IYQueComplain.class);
        verify(complaints).saveAndFlush(saved.capture());
        assertThat(saved.getValue()).extracting("id", "complainUserContent", "complainUserPhone",
                        "complainType", "complainTime", "handleContent", "handleWeUserId", "handleState")
                .containsExactly(42L, "原投诉", "原联系方式", 102, new Date(123000L), "已回访", "operator", 2);
        assertThat(saved.getValue().getHandleTime()).isAfter(new Date(1L));
        verifyNoInteractions(annexes);
    }

    @Test
    void onlyNewHandlingEvidenceCanBeAddedAndClientFieldsCannotReplaceOriginalData() {
        when(complaints.findForUpdateById(42L)).thenReturn(Optional.of(original));
        IYqueComplainAnnex originalFile = new IYqueComplainAnnex(71L, 42L, 1, "original.jpg");
        IYqueComplainAnnex otherFile = new IYqueComplainAnnex(72L, 99L, 2, "other.jpg");
        IYqueComplainAnnex newFile = new IYqueComplainAnnex(null, 99L, 2, "proof.jpg");
        IYQueComplain request = IYQueComplain.builder().id(42L).handleContent("已处理")
                .complainType(999).complainUserContent("伪造内容").complainUserPhone("伪造号码")
                .complainTime(new Date(1L))
                .complainAnnexList(List.of(originalFile, otherFile, newFile,
                        new IYqueComplainAnnex(null, null, 1, "customer.jpg"),
                        new IYqueComplainAnnex(null, null, null, "more.jpg"))).build();

        assertThat(controller.handleComplaint(request).getCode()).isEqualTo(HttpStatus.SUCCESS);

        verify(annexes).saveAll(savedAnnexes.capture());
        assertThat(savedAnnexes.getValue()).containsExactly(
                new IYqueComplainAnnex(null, 42L, 2, "proof.jpg"),
                new IYqueComplainAnnex(null, 42L, 2, "more.jpg"));
        verifyNoMoreInteractions(annexes);
        verify(complaints).saveAndFlush(same(original));
        assertThat(original).extracting("complainUserContent", "complainUserPhone", "complainType", "complainTime")
                .containsExactly("原投诉", "原联系方式", 102, new Date(123000L));
    }

    @Test
    void missingIdCannotCreateAComplaint() {
        ResponseResult<?> result = controller.handleComplaint(IYQueComplain.builder().handleContent("处理").build());
        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        verifyNoInteractions(complaints, annexes);
    }

    @ParameterizedTest
    @NullAndEmptySource
    @ValueSource(strings = {"  "})
    void missingHandlingContentCannotMarkTheComplaintHandled(String content) {
        ResponseResult<?> result = controller.handleComplaint(IYQueComplain.builder().id(42L).handleContent(content).build());
        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        assertThat(result.getMsg()).contains("处理内容");
        verifyNoInteractions(complaints, annexes);
    }

    @Test
    void missingLoggedInUserCannotBeReplacedByAClientSuppliedName() {
        MockHttpServletRequest request = new MockHttpServletRequest();
        request.addHeader("Authorization", "Bearer " + JwtUtils.generateToken(null));
        RequestContextHolder.setRequestAttributes(new ServletRequestAttributes(request));

        ResponseResult<?> result = controller.handleComplaint(IYQueComplain.builder().id(42L)
                .handleContent("处理").handleWeUserId("forged").build());

        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        assertThat(result.getMsg()).contains("处理人");
        verifyNoInteractions(complaints, annexes);
    }

    @ParameterizedTest
    @NullAndEmptySource
    @ValueSource(strings = {"  ", "bad file", "javascript:alert(1)", "https://"})
    void invalidNewEvidenceRejectsTheEntireSubmission(String url) {
        IYQueComplain request = IYQueComplain.builder().id(42L).handleContent("处理")
                .complainAnnexList(List.of(new IYqueComplainAnnex(null, null, 2, "valid.jpg"),
                        new IYqueComplainAnnex(null, null, 2, url))).build();

        ResponseResult<?> result = controller.handleComplaint(request);

        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        assertThat(result.getMsg()).contains("处理证明");
        verifyNoInteractions(complaints, annexes);
    }

    @Test
    void unknownIdCannotCreateAComplaint() {
        when(complaints.findForUpdateById(99L)).thenReturn(Optional.empty());
        ResponseResult<?> result = controller.handleComplaint(IYQueComplain.builder().id(99L).handleContent("处理").build());
        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        verify(complaints, never()).saveAndFlush(any());
        verifyNoInteractions(annexes);
    }

    @Test
    void repeatedSubmissionPreservesThePreviousHandlingRecord() {
        original.setHandleState(2);
        original.setHandleContent("原处理意见");
        original.setHandleWeUserId("previous");
        when(complaints.findForUpdateById(42L)).thenReturn(Optional.of(original));
        ResponseResult<?> result = controller.handleComplaint(IYQueComplain.builder().id(42L).handleContent("覆盖").build());
        assertThat(result.getCode()).isEqualTo(HttpStatus.ERROR);
        assertThat(original.getHandleContent()).isEqualTo("原处理意见");
        assertThat(original.getHandleWeUserId()).isEqualTo("previous");
        verify(complaints, never()).saveAndFlush(any());
        verifyNoInteractions(annexes);
    }
}
